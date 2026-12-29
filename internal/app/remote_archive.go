package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// remotePackSource reads a single archive/pack file stored on a storage node
// through byte-range reads. It backs both .rmopk primary storage on remote
// nodes and direct tar/zip/7z reading from remote nodes.
type remotePackSource struct {
	target *remoteTarget
	client nodeClient
	root   string
	rel    string
}

func newRemotePackSource(target *remoteTarget, client nodeClient, root, rel string) *remotePackSource {
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	return &remotePackSource{target: target, client: client, root: strings.TrimSpace(root), rel: rel}
}

func (s *remotePackSource) Identity() string {
	id := int64(0)
	if s.target != nil {
		id = s.target.backendID
	}
	return fmt.Sprintf("remotepack|%d|%s|%s", id, s.root, s.rel)
}

func (s *remotePackSource) CacheFiles() bool      { return true }
func (s *remotePackSource) ReadAheadBlocks() bool { return false }

func (s *remotePackSource) CacheVersion(ctx context.Context) (string, error) {
	meta, err := s.ReadMeta(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s|%d|%d", s.Identity(), meta.Size, meta.ModTime.UnixNano()), nil
}

func (s *remotePackSource) ReadMeta(ctx context.Context) (packSourceMeta, error) {
	info, err := s.client.Stat(ctx, s.root, s.rel)
	if err != nil {
		return packSourceMeta{}, nodeStorageErr(err)
	}
	return packSourceMeta{Size: info.Size, ModTime: info.ModTime, ETag: info.ETag}, nil
}

func (s *remotePackSource) OpenRange(ctx context.Context, off, length int64) (io.ReadCloser, error) {
	rc, _, err := s.client.Open(ctx, s.root, s.rel, off, length)
	if err != nil {
		return nil, nodeStorageErr(err)
	}
	return rc, nil
}

// openRemotePackSource resolves a remote:// archive reference to a readable
// packSource backed by the current node connection.
func (a *App) openRemotePackSource(root string, backendID int64) (*remotePackSource, error) {
	refID, rel, ok := parseRemoteRef(root)
	if !ok || rel == "" {
		return nil, errGameFileNotFound
	}
	if backendID > 0 && backendID != refID {
		return nil, fmt.Errorf("%w: remote backend mismatch", errStorageUnavailable)
	}
	target, err := a.resolveRemoteTarget(refID)
	if err != nil {
		return nil, err
	}
	client, err := target.client(a)
	if err != nil {
		return nil, err
	}
	return newRemotePackSource(target, client, target.rootName(), rel), nil
}

func (a *App) buildRemoteArchiveCandidate(ctx context.Context, target *remoteTarget, client nodeClient, rel, kind string) (GameCandidate, bool) {
	if target == nil || client == nil {
		return GameCandidate{}, false
	}
	kind = normalizeStorageKind(kind)
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	if rel == "" {
		return GameCandidate{}, false
	}
	rootURL := canonicalRemoteRoot(target.backendID, rel)
	src := newRemotePackSource(target, client, target.rootName(), rel)
	gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", int64(localPackCacheFileLimit))
	var meta scannedMeta
	var ok bool
	var err error
	if kind == storageKindPack() {
		meta, ok = detectGameFS(ctx, gfs, path.Base(rel))
	} else {
		meta, ok, err = detectDirectArchiveGameFS(ctx, gfs, path.Base(rel))
		if err != nil {
			return GameCandidate{}, false
		}
	}
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:               rootURL,
		Name:               meta.Name,
		Engine:             meta.Engine,
		WebRoot:            displayWebRoot(meta.WebPrefix),
		Title:              meta.Title,
		Version:            meta.Version,
		IconPath:           meta.IconPath,
		HasIcon:            meta.HasIcon,
		Directory:          meta.Directory,
		StorageKind:        kind,
		StorageBackendID:   target.backendID,
		StorageBackendName: target.backendName,
	}
	if g, err := a.store.GetGameByRoot(rootURL); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

// writeRemoteBytes uploads a byte slice to a node file in bounded chunks.
func writeRemoteBytes(ctx context.Context, client nodeClient, root, path string, data []byte) error {
	_, err := writeRemoteStream(ctx, client, root, path, bytes.NewReader(data))
	return err
}

// writeRemoteReader uploads an io.Reader to a node file in bounded chunks,
// truncating the destination on the first chunk.
func writeRemoteReader(ctx context.Context, client nodeClient, root, destPath string, r io.Reader) (int64, error) {
	return writeRemoteStream(ctx, client, root, destPath, r)
}

func writeRemoteStream(ctx context.Context, client nodeClient, root, destPath string, r io.Reader) (int64, error) {
	const chunkSize = 512 << 10
	buf := make([]byte, chunkSize)
	var offset int64
	first := true
	for {
		n, readErr := r.Read(buf)
		if n > 0 {
			if err := client.Write(ctx, root, destPath, offset, first, buf[:n]); err != nil {
				return offset, err
			}
			first = false
			offset += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return offset, readErr
		}
	}
	if first {
		if err := client.Write(ctx, root, destPath, 0, true, nil); err != nil {
			return 0, err
		}
	}
	return offset, nil
}

// remoteFileModTime converts node nanoseconds for callers that need a time.
func remoteFileModTime(ns int64) time.Time {
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}
