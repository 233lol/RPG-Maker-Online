package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"rpgmaker-online/internal/httpcache"
	"strings"
	"syscall"
	"time"
)

// gameFileInfo describes a regular file inside a game's storage backend.
type gameFileInfo struct {
	Size    int64
	ModTime time.Time
	ETag    string
}

// gameDirEntry is one direct child of a directory listing.
type gameDirEntry struct {
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
	// ETag is populated by listings that already include object metadata
	// (currently S3 ListObjectsV2) so packers can reuse it without a HEAD.
	ETag string
}

var (
	errGameFileNotFound           = errors.New("game file not found")
	errStorageUnavailable         = errors.New("无法访问该存储源")
	errObjectStorageNotConfigured = errors.New("对象存储未配置")
)

// gameFS is the storage abstraction beneath all game file reads, listings and
// scans. Paths are slash-separated and relative to the game root (the
// directory that contains package.json, www/ or index.html).
type gameFS interface {
	// Identity uniquely identifies the backend + root + web prefix so caches
	// derived from one storage configuration are invalidated after switching.
	Identity() string
	// Stat returns metadata for a regular file.
	Stat(ctx context.Context, rel string) (gameFileInfo, error)
	// Open opens a regular file. offset >= 0 starts reading at that byte;
	// length >= 0 limits the number of bytes returned.
	Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error)
	// ReadFile reads up to limit bytes (limit <= 0 uses defaultReadLimit).
	ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error)
	// List returns direct children of a directory ("" or "." is the game root).
	List(ctx context.Context, rel string) ([]gameDirEntry, error)
}

const defaultGameReadLimit = 8 << 20

// cleanGameRel validates a slash-separated path relative to a game root and
// removes redundant separators. Traversal segments are rejected.
func cleanGameRel(rel string) (string, bool) {
	if strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return "", false
	}
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return "", true
	}
	parts := strings.Split(rel, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		switch seg {
		case "", ".":
			continue
		case "..":
			return "", false
		default:
			out = append(out, seg)
		}
	}
	return strings.Join(out, "/"), true
}

// joinGameRel joins slash-separated relative path components.
func joinGameRel(parts ...string) string {
	var segs []string
	for _, p := range parts {
		p = strings.Trim(p, "/")
		if p == "" || p == "." {
			continue
		}
		segs = append(segs, p)
	}
	if len(segs) == 0 {
		return ""
	}
	return path.Clean(strings.Join(segs, "/"))
}

func normalizeExtensionPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ""
	}
	segs := strings.Split(p, "/")
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

// normalizeObjectPrefix normalizes an S3 object key prefix (no leading or
// trailing slash, forward slashes, no traversal segments).
func normalizeObjectPrefix(p string) string {
	return config.NormalizeObjectPrefix(p)
}

func storageKindLocal() string { return "local" }
func storageKindS3() string    { return "s3" }
func storageKindSMB() string   { return "smb" }
func storageKindPack() string  { return "pack" }
func storageKindTar() string   { return "tar" }
func storageKindZip() string   { return "zip" }
func storageKind7z() string    { return "7z" }

func normalizeStorageKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case storageKindS3():
		return storageKindS3()
	case storageKindSMB(), "cifs":
		return storageKindSMB()
	case storageKindRemote(), "node", "agent":
		return storageKindRemote()
	case storageKindPack(), "archive", "rmopk":
		return storageKindPack()
	case storageKindTar():
		return storageKindTar()
	case storageKindZip():
		return storageKindZip()
	case storageKind7z():
		return storageKind7z()
	default:
		return storageKindLocal()
	}
}

// isArchiveStorageKind reports whether the game is read from a single archive
// file/object (custom .rmopk pack or directly-read .tar/.zip/.7z).
func isArchiveStorageKind(kind string) bool {
	k := normalizeStorageKind(kind)
	return k == storageKindPack() || k == storageKindTar() || k == storageKindZip() || k == storageKind7z()
}

func isPackRootPath(root string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(root)), "s3://")
}

func canonicalS3Root(bucket, prefix string) string {
	bucket = strings.TrimSpace(bucket)
	prefix = normalizeObjectPrefix(prefix)
	if prefix == "" {
		return "s3://" + bucket
	}
	return "s3://" + bucket + "/" + prefix
}

func canonicalS3WebRoot(bucket, prefix, webPrefix string) string {
	root := canonicalS3Root(bucket, prefix)
	webPrefix = normalizeObjectPrefix(webPrefix)
	if webPrefix == "" {
		return root
	}
	return root + "/" + webPrefix
}

func parseS3Ref(ref string) (bucket, prefix string, ok bool) {
	ref = strings.TrimSpace(ref)
	if len(ref) < 5 || !strings.EqualFold(ref[:5], "s3://") {
		return "", "", false
	}
	rest := ref[5:]
	rest = strings.TrimLeft(rest, "/")
	if rest == "" {
		return "", "", false
	}
	bucket = rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		bucket = rest[:i]
		prefix = rest[i+1:]
	}
	if bucket == "" {
		return "", "", false
	}
	return bucket, normalizeObjectPrefix(prefix), true
}

// localGameFS implements gameFS over a local directory using os.Root for path
// isolation, preserving the existing read-only directory semantics.
type localGameFS struct {
	rootPath  string
	webPrefix string
	identity  string
}

func newLocalGameFS(rootPath, webPrefix string) *localGameFS {
	webPrefix = normalizeExtensionPath(webPrefix)
	return &localGameFS{
		rootPath:  rootPath,
		webPrefix: webPrefix,
		identity:  "local|" + rootPath + "|" + webPrefix,
	}
}

func (l *localGameFS) Identity() string { return l.identity }

// localStorageFileError distinguishes missing files (404) from backend
// failures such as an offline SMB share or permission problems (503).
func localStorageFileError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) {
		return errGameFileNotFound
	}
	return fmt.Errorf("%w: %v", errStorageUnavailable, err)
}

type localGameFile struct {
	io.Reader
	f    *os.File
	root *os.Root
}

func (f *localGameFile) Close() error {
	err1 := f.f.Close()
	err2 := f.root.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func (l *localGameFS) openFile(rel string) (*os.File, *os.Root, gameFileInfo, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, nil, gameFileInfo{}, errGameFileNotFound
	}
	root, err := os.OpenRoot(l.rootPath)
	if err != nil {
		// Any failure opening the game root itself (missing/unmounted share,
		// permission problem, ...) is a source availability error, not a
		// missing file inside the game.
		return nil, nil, gameFileInfo{}, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	f, err := root.Open(filepath.FromSlash(clean))
	if err != nil {
		root.Close()
		return nil, nil, gameFileInfo{}, localStorageFileError(err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		root.Close()
		return nil, nil, gameFileInfo{}, localStorageFileError(err)
	}
	if st.IsDir() {
		f.Close()
		root.Close()
		return nil, nil, gameFileInfo{}, errGameFileNotFound
	}
	info := gameFileInfo{Size: st.Size(), ModTime: st.ModTime(), ETag: localFileETag(st)}
	return f, root, info, nil
}

func localFileETag(st os.FileInfo) string {
	return httpcache.FileETagWithChange(st.ModTime(), st.Size(), httpcache.FileChangeTime(st))
}

// localServingFile keeps the game root open for the lifetime of a direct file
// response so path isolation (os.Root) remains enforced while net/http reads
// and seeks the descriptor.
type localServingFile struct {
	f    *os.File
	root *os.Root
}

func (f *localServingFile) Read(p []byte) (int, error) { return f.f.Read(p) }
func (f *localServingFile) Seek(offset int64, whence int) (int64, error) {
	return f.f.Seek(offset, whence)
}
func (f *localServingFile) Close() error {
	err1 := f.f.Close()
	err2 := f.root.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

// gameServingFS is implemented by local-style backends that can hand a seekable
// file descriptor to net/http for sendfile-backed streaming responses.
type gameServingFS interface {
	OpenServing(ctx context.Context, rel string) (io.ReadSeekCloser, gameFileInfo, error)
}

func (l *localGameFS) OpenServing(ctx context.Context, rel string) (io.ReadSeekCloser, gameFileInfo, error) {
	f, root, info, err := l.openFile(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	return &localServingFile{f: f, root: root}, info, nil
}

func (l *localGameFS) Stat(ctx context.Context, rel string) (gameFileInfo, error) {
	f, root, info, err := l.openFile(rel)
	if err != nil {
		return gameFileInfo{}, err
	}
	f.Close()
	root.Close()
	return info, nil
}

func (l *localGameFS) Open(ctx context.Context, rel string, offset, length int64) (io.ReadCloser, gameFileInfo, error) {
	f, root, info, err := l.openFile(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			f.Close()
			root.Close()
			return nil, gameFileInfo{}, errGameFileNotFound
		}
	}
	var reader io.Reader = f
	if length >= 0 {
		reader = io.LimitReader(f, length)
	}
	return &localGameFile{Reader: reader, f: f, root: root}, info, nil
}

func (l *localGameFS) ReadFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = defaultGameReadLimit
	}
	f, root, _, err := l.openFile(rel)
	if err != nil {
		return nil, err
	}
	defer func() {
		f.Close()
		root.Close()
	}()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (l *localGameFS) ReadFileForServing(ctx context.Context, rel string, limit int64) ([]byte, gameFileInfo, error) {
	f, root, info, err := l.openFile(rel)
	if err != nil {
		return nil, gameFileInfo{}, err
	}
	defer func() {
		f.Close()
		root.Close()
	}()
	if limit <= 0 || info.Size > limit {
		return nil, info, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size+1))
	if err != nil {
		return nil, info, err
	}
	if int64(len(data)) != info.Size {
		return nil, info, fmt.Errorf("%w: file size changed while reading", errStorageUnavailable)
	}
	return data, info, nil
}

func (l *localGameFS) List(ctx context.Context, rel string) ([]gameDirEntry, error) {
	clean, ok := cleanGameRel(rel)
	if !ok {
		return nil, errGameFileNotFound
	}
	root, err := os.OpenRoot(l.rootPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	defer root.Close()
	name := filepath.FromSlash(clean)
	if name == "" {
		name = "."
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, localStorageFileError(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, localStorageFileError(err)
	}
	if !st.IsDir() {
		return nil, errGameFileNotFound
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, localStorageFileError(err)
	}
	out := make([]gameDirEntry, 0, len(entries))
	for _, e := range entries {
		entry := gameDirEntry{Name: e.Name(), IsDir: e.IsDir()}
		if !entry.IsDir {
			if info, err := e.Info(); err == nil {
				entry.Size = info.Size()
				entry.ModTime = info.ModTime()
				entry.ETag = localFileETag(info)
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

// gameWebPrefix returns the slash-separated web root relative to the game root.
func gameWebPrefix(g Game) string {
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindS3() || kind == storageKindSMB() || kind == storageKindRemote() || isArchiveStorageKind(g.StorageKind) {
		return normalizeObjectPrefix(g.WebPrefix)
	}
	if g.RootPath == "" || g.WebRoot == "" {
		return ""
	}
	rel, err := filepath.Rel(g.RootPath, g.WebRoot)
	if err != nil {
		return ""
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || strings.HasPrefix(rel, "..") {
		if rel == "." {
			return ""
		}
		return ""
	}
	return rel
}

// gameStorageIdentity is a cache key fragment that changes whenever a game's
// storage backend or location changes.
func gameStorageIdentity(g Game) string {
	kind := normalizeStorageKind(g.StorageKind)
	if kind == storageKindS3() {
		return fmt.Sprintf("s3|%d|%s|%s|%s", g.BackendID, g.S3Bucket, g.S3Prefix, g.WebPrefix)
	}
	if kind == storageKindSMB() {
		return fmt.Sprintf("smb|%d|%s|%s", g.BackendID, g.RootPath, g.WebPrefix)
	}
	if kind == storageKindRemote() {
		return fmt.Sprintf("remote|%d|%s|%s", g.BackendID, g.RootPath, g.WebPrefix)
	}
	if isArchiveStorageKind(kind) {
		if isPackRootPath(g.RootPath) || isSMBRootPath(g.RootPath) || isRemoteRootPath(g.RootPath) {
			return fmt.Sprintf("%s|%d|%s|%s", kind, g.BackendID, g.RootPath, g.WebPrefix)
		}
		if st, err := os.Stat(g.RootPath); err == nil && st.Mode().IsRegular() {
			return fmt.Sprintf("%s|%s|%d|%d|%s", kind, g.RootPath, st.Size(), st.ModTime().UnixNano(), g.WebPrefix)
		}
		return kind + "|" + g.RootPath + "|" + g.WebPrefix
	}
	return "local|" + g.RootPath + "|" + g.WebRoot
}

// gameStorageFor returns the storage implementation for g.
func (a *App) gameStorageFor(g Game) (gameFS, error) {
	if cached, handled, err := a.primaryCachedStorageFor(g); handled {
		return cached, err
	}
	webPrefix := gameWebPrefix(g)
	if isArchiveStorageKind(g.StorageKind) {
		kind := normalizeStorageKind(g.StorageKind)
		root := strings.TrimSpace(g.RootPath)
		if root == "" {
			return nil, errGameFileNotFound
		}
		var fileLimit int64
		if isPackRootPath(root) {
			bucket, key, ok := parseS3Ref(root)
			if !ok || key == "" {
				return nil, errGameFileNotFound
			}
			target, err := a.resolveS3Target(g.BackendID)
			if err != nil {
				return nil, err
			}
			if !strings.EqualFold(bucket, target.bucket) {
				return nil, errStorageUnavailable
			}
			if a.cfg.S3CacheEntryLimit() > 0 {
				fileLimit = a.cfg.S3CacheEntryLimit()
			}
			src := newS3PackSource(target.svc, bucket, key)
			return newArchiveGameFSForKind(kind, src, a.packCache, webPrefix, fileLimit), nil
		}
		if isSMBRootPath(root) {
			refID, rel, ok := parseSMBRef(root)
			if !ok || rel == "" {
				return nil, errGameFileNotFound
			}
			if g.BackendID > 0 && g.BackendID != refID {
				return nil, errStorageUnavailable
			}
			target, err := a.resolveSMBTarget(refID)
			if err != nil {
				return nil, err
			}
			fileLimit = int64(localPackCacheFileLimit)
			src := newSMBPackSource(target.svc, rel)
			return newArchiveGameFSForKind(kind, src, a.packCache, webPrefix, fileLimit), nil
		}
		if isRemoteRootPath(root) {
			refID, rel, ok := parseRemoteRef(root)
			if !ok || rel == "" {
				return nil, errGameFileNotFound
			}
			if g.BackendID > 0 && g.BackendID != refID {
				return nil, errStorageUnavailable
			}
			target, err := a.resolveRemoteTarget(refID)
			if err != nil {
				return nil, err
			}
			client, err := target.client(a)
			if err != nil {
				return nil, err
			}
			fileLimit = int64(localPackCacheFileLimit)
			if limit := a.cfg.S3CacheEntryLimit(); limit > 0 && limit < fileLimit {
				fileLimit = limit
			}
			src := newRemotePackSource(target, client, target.rootName(), rel)
			return newArchiveGameFSForKind(kind, src, a.packCache, webPrefix, fileLimit), nil
		}
		if st, err := os.Stat(root); err != nil || !st.Mode().IsRegular() {
			return nil, errGameFileNotFound
		}
		src := newLocalPackSource(root)
		fileLimit = int64(localPackCacheFileLimit)
		if limit := a.cfg.S3CacheEntryLimit(); limit > 0 && limit < fileLimit {
			fileLimit = limit
		}
		return newArchiveGameFSForKind(kind, src, a.packCache, webPrefix, fileLimit), nil
	}
	if kind := normalizeStorageKind(g.StorageKind); kind == storageKindS3() || kind == storageKindSMB() || kind == storageKindRemote() {
		return a.originDirectoryGameFS(g)
	}
	if strings.TrimSpace(g.RootPath) == "" {
		return nil, errGameFileNotFound
	}
	return newLocalGameFS(g.RootPath, webPrefix), nil
}

// originDirectoryGameFS builds the direct S3/SMB directory filesystem for g
// without any local cache layer.
func (a *App) originDirectoryGameFS(g Game) (gameFS, error) {
	webPrefix := gameWebPrefix(g)
	if normalizeStorageKind(g.StorageKind) == storageKindS3() {
		target, err := a.resolveS3Target(g.BackendID)
		if err != nil {
			return nil, err
		}
		bucket := strings.TrimSpace(g.S3Bucket)
		prefix := normalizeObjectPrefix(g.S3Prefix)
		if bucket == "" || prefix == "" {
			if b, p, ok := parseS3Ref(g.RootPath); ok {
				if bucket == "" {
					bucket = b
				}
				if prefix == "" {
					prefix = p
				}
			}
		}
		if bucket == "" {
			return nil, errStorageUnavailable
		}
		if !strings.EqualFold(bucket, target.bucket) {
			return nil, errStorageUnavailable
		}
		return newS3GameFS(target.svc, bucket, prefix, webPrefix), nil
	}
	if normalizeStorageKind(g.StorageKind) == storageKindRemote() {
		return a.remoteGameFSForGame(g)
	}
	if normalizeStorageKind(g.StorageKind) == storageKindSMB() {
		refID, rel, ok := parseSMBRef(g.RootPath)
		if !ok {
			return nil, errGameFileNotFound
		}
		backendID := g.BackendID
		if backendID <= 0 {
			backendID = refID
		} else if backendID != refID {
			return nil, errStorageUnavailable
		}
		target, err := a.resolveSMBTarget(backendID)
		if err != nil {
			return nil, err
		}
		return newSMBGameFS(target.svc, rel, webPrefix), nil
	}
	return nil, errGameFileNotFound
}

// storageErrorStatus maps storage errors to HTTP status codes: missing files
// stay 404 while backend failures become an explicit 5xx (503 by default).
func storageErrorIsNotFound(err error) bool {
	return errors.Is(err, errGameFileNotFound) || errors.Is(err, os.ErrNotExist)
}
