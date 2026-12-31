package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var errPrimaryStorageNotSet = errors.New("未设置主存储后端")

// PrimaryStorageEntry is one file or directory inside the primary storage
// backend. Paths are slash-separated and relative to the backend root.
type PrimaryStorageEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size,omitempty"`
	ModTime  int64  `json:"mod_time,omitempty"`
	GameID   int64  `json:"game_id,omitempty"`
	GameName string `json:"game_name,omitempty"`
}

type PrimaryStorageListing struct {
	BackendID   int64                 `json:"backend_id"`
	BackendName string                `json:"backend_name"`
	BackendKind string                `json:"backend_kind"`
	Path        string                `json:"path"`
	Parent      string                `json:"parent,omitempty"`
	HasParent   bool                  `json:"has_parent"`
	Entries     []PrimaryStorageEntry `json:"entries"`
}

// primaryStorage resolves the configured primary storage backend (the backend
// previously called the default storage backend) and exposes managed file
// operations limited to its root/prefix.
type primaryStorage struct {
	backendID int64
	name      string
	kind      string
	root      string // local canonical root directory
	bucket    string // S3 bucket
	prefix    string // S3 backend prefix
	smb       *smbTarget
	s3        *s3Target
	app       *App
	remote    *remoteTarget
}

func (a *App) resolvePrimaryStorage() (*primaryStorage, error) {
	id := a.defaultStorageBackendID()
	if id <= 0 {
		return nil, errPrimaryStorageNotSet
	}
	rt, ok := a.backendRuntimeByID(id)
	if !ok {
		return nil, errStorageBackendNotFound
	}
	if !rt.rec.Enabled {
		return nil, errStorageBackendDisabled
	}
	ps := &primaryStorage{backendID: id, name: rt.rec.Name, kind: normalizeStorageBackendKind(rt.rec.Kind)}
	switch ps.kind {
	case storageBackendKindLocal:
		target, err := a.resolveLocalBackendTarget(id)
		if err != nil {
			return nil, err
		}
		ps.root = target.rootPath
	case storageBackendKindSMB:
		target, err := a.resolveSMBTarget(id)
		if err != nil {
			return nil, err
		}
		ps.smb = target
	case storageBackendKindS3:
		target, err := a.resolveS3Target(id)
		if err != nil {
			return nil, err
		}
		ps.bucket, ps.prefix, ps.s3 = target.bucket, normalizeObjectPrefix(target.defaultPrefix), target
	case storageBackendKindRemote:
		target, err := a.resolveRemoteTarget(id)
		if err != nil {
			return nil, err
		}
		ps.remote = target
		ps.app = a
	default:
		return nil, errStorageBackendNotFound
	}
	return ps, nil
}

func (ps *primaryStorage) cleanRel(rel string) (string, error) {
	clean, ok := cleanGameRel(strings.TrimSpace(rel))
	if !ok {
		return "", errors.New("路径无效")
	}
	return clean, nil
}

func (ps *primaryStorage) localAbs(rel string) (string, error) {
	if ps.kind != storageBackendKindLocal {
		return "", errors.New("不是本地主存储后端")
	}
	abs := ps.root
	if rel != "" {
		abs = filepath.Join(ps.root, filepath.FromSlash(rel))
	}
	if _, ok := relativeWithinRoot(ps.root, abs); !ok {
		return "", errors.New("路径必须位于主存储后端根目录内")
	}
	return abs, nil
}

func (ps *primaryStorage) remoteClient() (nodeClient, string, error) {
	if ps.remote == nil || ps.app == nil {
		return nil, "", errStorageUnavailable
	}
	client, err := ps.remote.client(ps.app)
	if err != nil {
		return nil, "", err
	}
	return client, ps.remote.rootName(), nil
}

func (ps *primaryStorage) s3FullKey(rel string) string {
	return joinGameRel(ps.prefix, rel)
}

func (ps *primaryStorage) s3ObjectsAt(ctx context.Context, rel string) ([]s3ListedObject, error) {
	full := ps.s3FullKey(rel)
	listPrefix := full
	if listPrefix != "" {
		listPrefix += "/"
	}
	objs, err := ps.s3.svc.ListAllObjects(ctx, ps.bucket, listPrefix)
	if err != nil {
		return nil, classifyS3Error(err)
	}
	if full != "" {
		meta, err := ps.s3.svc.HeadObject(ctx, ps.bucket, full)
		if err == nil {
			objs = append([]s3ListedObject{{Key: full, Size: meta.Size}}, objs...)
		} else if !errors.Is(err, errGameFileNotFound) {
			return nil, err
		}
	}
	return objs, nil
}

// readFile reads a regular file from the primary storage backend, enforcing
// limit > 0.
func (ps *primaryStorage) readFile(ctx context.Context, rel string, limit int64) ([]byte, error) {
	clean, err := ps.cleanRel(rel)
	if err != nil {
		return nil, err
	}
	if clean == "" {
		return nil, errors.New("路径无效")
	}
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(clean)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, errGameFileNotFound
			}
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if st.IsDir() {
			return nil, errors.New("不是文件")
		}
		if limit > 0 && st.Size() > limit {
			return nil, errors.New("文件过大")
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return data, nil
	case storageBackendKindSMB:
		data, err := ps.smb.svc.ReadFile(ctx, clean, limit)
		if err != nil {
			if smbIsNotFound(err) {
				return nil, errGameFileNotFound
			}
			return nil, classifySMBError(err)
		}
		return data, nil
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return nil, err
		}
		data, err := client.ReadFile(ctx, root, clean, limit)
		if err != nil {
			return nil, nodeStorageErr(err)
		}
		return data, nil
	default:
		key := ps.s3FullKey(clean)
		rc, err := ps.s3.svc.GetObject(ctx, ps.bucket, key, 0, -1)
		if err != nil {
			return nil, classifyS3Error(err)
		}
		defer rc.Close()
		var reader io.Reader = rc
		if limit > 0 {
			reader = io.LimitReader(rc, limit+1)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		if limit > 0 && int64(len(data)) > limit {
			return nil, errors.New("文件过大")
		}
		return data, nil
	}
}

// writeFile atomically writes a regular file to the primary storage backend.
func (ps *primaryStorage) writeFile(ctx context.Context, rel string, data []byte) error {
	clean, err := ps.cleanRel(rel)
	if err != nil {
		return err
	}
	if clean == "" {
		return errors.New("路径无效")
	}
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(clean)
		if err != nil {
			return err
		}
		dir := filepath.Dir(abs)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		tmp, err := os.CreateTemp(dir, ".rmo-image-*")
		if err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		tmpName := tmp.Name()
		_, writeErr := tmp.Write(data)
		closeErr := tmp.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(tmpName)
			if writeErr != nil {
				return fmt.Errorf("%w: %v", errStorageUnavailable, writeErr)
			}
			return fmt.Errorf("%w: %v", errStorageUnavailable, closeErr)
		}
		if err := os.Rename(tmpName, abs); err != nil {
			_ = os.Remove(tmpName)
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return nil
	case storageBackendKindSMB:
		if parent := path.Dir(clean); parent != "." && parent != "/" && parent != "" {
			if err := ps.smb.svc.MkdirAll(ctx, parent); err != nil {
				return classifySMBError(err)
			}
		}
		tmpRel := clean + ".rmo-image-" + randomToken(6) + ".tmp"
		if err := ps.smb.svc.Upload(ctx, tmpRel, bytes.NewReader(data), int64(len(data))); err != nil {
			_ = ps.smb.svc.Remove(context.Background(), tmpRel)
			return classifySMBError(err)
		}
		if err := ps.smb.svc.Rename(ctx, tmpRel, clean); err != nil {
			_ = ps.smb.svc.Remove(context.Background(), tmpRel)
			return classifySMBError(err)
		}
		return nil
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return err
		}
		tmpRel := clean + ".rmo-tmp-" + randomToken(6)
		if err := writeRemoteBytes(ctx, client, root, tmpRel, data); err != nil {
			return nodeStorageErr(err)
		}
		if err := client.Move(ctx, root, tmpRel, clean); err != nil {
			_ = client.Delete(context.Background(), root, tmpRel)
			return nodeStorageErr(err)
		}
		ps.remote.clearCaches()
		return nil
	default:
		key := ps.s3FullKey(clean)
		if err := ps.s3.svc.Upload(ctx, ps.bucket, key, bytes.NewReader(data), int64(len(data))); err != nil {
			return err
		}
		ps.s3.svc.invalidatePrefix(ps.bucket, key)
		return nil
	}
}

func (ps *primaryStorage) exists(ctx context.Context, rel string) (bool, error) {
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(rel)
		if err != nil {
			return false, err
		}
		if _, err := os.Stat(abs); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return true, nil
	case storageBackendKindSMB:
		_, err := ps.smb.svc.statRaw(ctx, rel)
		if err == nil {
			return true, nil
		}
		if smbIsNotFound(err) {
			return false, nil
		}
		return false, classifySMBError(err)
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return false, err
		}
		clean, err := ps.cleanRel(rel)
		if err != nil {
			return false, err
		}
		if clean == "" {
			_, err := client.List(ctx, root, "")
			return err == nil, nodeStorageErr(err)
		}
		if _, err = client.Stat(ctx, root, clean); err == nil {
			return true, nil
		} else if _, lerr := client.List(ctx, root, clean); lerr == nil {
			return true, nil
		} else if storageErrorIsNotFound(nodeStorageErr(err)) && storageErrorIsNotFound(nodeStorageErr(lerr)) {
			return false, nil
		} else {
			return false, nodeStorageErr(err)
		}
	default:
		objs, err := ps.s3ObjectsAt(ctx, rel)
		if err != nil {
			return false, err
		}
		return len(objs) > 0, nil
	}
}

func (ps *primaryStorage) list(ctx context.Context, rel string) ([]PrimaryStorageEntry, error) {
	entries := []PrimaryStorageEntry{}
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(rel)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(ps.root); err != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		st, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("目录不存在")
			}
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if !st.IsDir() {
			return nil, errors.New("不是目录")
		}
		list, err := os.ReadDir(abs)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		for _, e := range list {
			info, err := e.Info()
			if err != nil {
				continue
			}
			entries = append(entries, PrimaryStorageEntry{
				Name: e.Name(), Path: joinGameRel(rel, e.Name()), IsDir: e.IsDir(), Size: info.Size(), ModTime: info.ModTime().Unix(),
			})
		}
	case storageBackendKindSMB:
		list, err := ps.smb.svc.List(ctx, rel)
		if err != nil {
			if smbIsNotFound(err) {
				return nil, errors.New("目录不存在")
			}
			return nil, classifySMBError(err)
		}
		for _, e := range list {
			entry := PrimaryStorageEntry{Name: e.Name, Path: joinGameRel(rel, e.Name), IsDir: e.IsDir}
			if !e.IsDir {
				if info, err := ps.smb.svc.Stat(ctx, entry.Path); err == nil {
					entry.Size = info.Size
					entry.ModTime = info.ModTime.Unix()
				}
			}
			entries = append(entries, entry)
		}
	case storageBackendKindS3:
		full := ps.s3FullKey(rel)
		listPrefix := full
		if listPrefix != "" {
			listPrefix += "/"
		}
		list, err := ps.s3.svc.ListDelimited(ctx, ps.bucket, listPrefix)
		if err != nil {
			return nil, classifyS3Error(err)
		}
		for _, e := range list {
			entry := PrimaryStorageEntry{Name: e.Name, Path: joinGameRel(rel, e.Name), IsDir: e.IsDir}
			if !e.IsDir {
				if meta, err := ps.s3.svc.HeadObject(ctx, ps.bucket, joinGameRel(full, e.Name)); err == nil {
					entry.Size = meta.Size
					entry.ModTime = meta.ModTime.Unix()
				}
			}
			entries = append(entries, entry)
		}
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return nil, err
		}
		clean, err := ps.cleanRel(rel)
		if err != nil {
			return nil, err
		}
		list, err := client.List(ctx, root, clean)
		if err != nil {
			mapped := nodeStorageErr(err)
			if storageErrorIsNotFound(mapped) {
				return nil, errors.New("目录不存在")
			}
			return nil, mapped
		}
		for _, e := range list {
			entries = append(entries, PrimaryStorageEntry{
				Name: e.Name, Path: joinGameRel(clean, e.Name), IsDir: e.IsDir, Size: e.Size,
				ModTime: e.ModTime.Unix(),
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (ps *primaryStorage) deletePath(ctx context.Context, rel string) error {
	if rel == "" {
		return errors.New("不能删除主存储根目录")
	}
	switch ps.kind {
	case storageBackendKindLocal:
		abs, err := ps.localAbs(rel)
		if err != nil {
			return err
		}
		if _, err := os.Stat(abs); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return errors.New("文件或目录不存在")
			}
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if err := os.RemoveAll(abs); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return nil
	case storageBackendKindSMB:
		if _, err := ps.smb.svc.statRaw(ctx, rel); err != nil {
			if smbIsNotFound(err) {
				return errors.New("文件或目录不存在")
			}
			return classifySMBError(err)
		}
		return classifySMBError(ps.smb.svc.RemoveAll(ctx, rel))
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return err
		}
		clean, err := ps.cleanRel(rel)
		if err != nil {
			return err
		}
		if err := client.Delete(ctx, root, clean); err != nil {
			mapped := nodeStorageErr(err)
			if storageErrorIsNotFound(mapped) {
				return errors.New("文件或目录不存在")
			}
			return mapped
		}
		ps.remote.clearCaches()
		return nil
	default:
		objs, err := ps.s3ObjectsAt(ctx, rel)
		if err != nil {
			return err
		}
		if len(objs) == 0 {
			return errors.New("文件或目录不存在")
		}
		keys := make([]string, 0, len(objs))
		for _, o := range objs {
			keys = append(keys, o.Key)
		}
		return ps.s3.svc.DeleteObjects(ctx, ps.bucket, keys)
	}
}

func (ps *primaryStorage) movePath(ctx context.Context, from, to string) error {
	if from == "" || to == "" {
		return errors.New("源路径和目标路径不能为空")
	}
	if from == to {
		return errors.New("源路径和目标路径相同")
	}
	if strings.HasPrefix(to, from+"/") {
		return errors.New("不能移动到自身或其子目录")
	}
	exists, err := ps.exists(ctx, to)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("目标路径已存在")
	}
	switch ps.kind {
	case storageBackendKindLocal:
		absFrom, err := ps.localAbs(from)
		if err != nil {
			return err
		}
		absTo, err := ps.localAbs(to)
		if err != nil {
			return err
		}
		if _, err := os.Stat(absFrom); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return errors.New("源文件或目录不存在")
			}
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if err := os.MkdirAll(filepath.Dir(absTo), 0o755); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if err := os.Rename(absFrom, absTo); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		return nil
	case storageBackendKindSMB:
		if _, err := ps.smb.svc.statRaw(ctx, from); err != nil {
			if smbIsNotFound(err) {
				return errors.New("源文件或目录不存在")
			}
			return classifySMBError(err)
		}
		if parent := path.Dir(to); parent != "." && parent != "/" && parent != "" {
			if err := ps.smb.svc.MkdirAll(ctx, parent); err != nil {
				return classifySMBError(err)
			}
		}
		return classifySMBError(ps.smb.svc.Rename(ctx, from, to))
	case storageBackendKindRemote:
		client, root, err := ps.remoteClient()
		if err != nil {
			return err
		}
		cleanFrom, err := ps.cleanRel(from)
		if err != nil {
			return err
		}
		cleanTo, err := ps.cleanRel(to)
		if err != nil {
			return err
		}
		if err := client.Move(ctx, root, cleanFrom, cleanTo); err != nil {
			mapped := nodeStorageErr(err)
			if storageErrorIsNotFound(mapped) {
				return errors.New("源文件或目录不存在")
			}
			return mapped
		}
		ps.remote.clearCaches()
		return nil
	default:
		objs, err := ps.s3ObjectsAt(ctx, from)
		if err != nil {
			return err
		}
		if len(objs) == 0 {
			return errors.New("源文件或目录不存在")
		}
		fullFrom := ps.s3FullKey(from)
		fullTo := ps.s3FullKey(to)
		copied := make([]string, 0, len(objs))
		for _, obj := range objs {
			newKey := fullTo
			if obj.Key != fullFrom {
				suffix := strings.TrimPrefix(obj.Key, fullFrom+"/")
				newKey = joinGameRel(fullTo, suffix)
			}
			rc, err := ps.s3.svc.GetObject(ctx, ps.bucket, obj.Key, 0, -1)
			if err != nil {
				return err
			}
			upErr := ps.s3.svc.Upload(ctx, ps.bucket, newKey, rc, obj.Size)
			rc.Close()
			if upErr != nil {
				if len(copied) > 0 {
					ps.s3.svc.deleteObjectsBestEffort(ps.bucket, copied)
				}
				return upErr
			}
			copied = append(copied, newKey)
		}
		oldKeys := make([]string, 0, len(objs))
		for _, o := range objs {
			oldKeys = append(oldKeys, o.Key)
		}
		if err := ps.s3.svc.DeleteObjects(ctx, ps.bucket, oldKeys); err != nil {
			ps.s3.svc.deleteObjectsBestEffort(ps.bucket, copied)
			return err
		}
		ps.s3.svc.invalidatePrefix(ps.bucket, fullFrom)
		ps.s3.svc.invalidatePrefix(ps.bucket, fullTo)
		return nil
	}
}

// storedRel maps a stored game/source storage location on the primary backend
// to a slash-separated path relative to the backend root.
func (ps *primaryStorage) storedRel(kind string, backendID int64, rootPath string) (string, bool) {
	switch ps.kind {
	case storageBackendKindLocal:
		// Local games registered without an explicit backend (id 0) are still
		// considered part of primary storage when they live inside its root.
		if backendID != 0 && backendID != ps.backendID {
			return "", false
		}
		rootPath = strings.TrimSpace(rootPath)
		if rootPath == "" {
			return "", false
		}
		if !filepath.IsAbs(rootPath) {
			if abs, err := canonicalPath(rootPath); err == nil {
				rootPath = abs
			} else {
				return "", false
			}
		}
		rel, ok := relativeWithinRoot(ps.root, rootPath)
		if !ok {
			return "", false
		}
		return rel, true
	case storageBackendKindSMB:
		if backendID != ps.backendID {
			return "", false
		}
		if normalizeStorageKind(kind) == storageKindSMB() || isArchiveStorageKind(kind) {
			refID, rel, ok := parseSMBRef(rootPath)
			if !ok || refID != ps.backendID {
				return "", false
			}
			return rel, true
		}
		return "", false
	case storageBackendKindS3:
		if backendID != ps.backendID {
			return "", false
		}
		bucket, key, ok := parseS3Ref(rootPath)
		if !ok || !strings.EqualFold(bucket, ps.bucket) {
			return "", false
		}
		if ps.prefix == "" {
			return key, true
		}
		if key == ps.prefix {
			return "", true
		}
		if !strings.HasPrefix(key, ps.prefix+"/") {
			return "", false
		}
		return strings.TrimPrefix(key, ps.prefix+"/"), true
	case storageBackendKindRemote:
		if backendID != ps.backendID {
			return "", false
		}
		refID, rel, ok := parseRemoteRef(rootPath)
		if !ok || refID != ps.backendID {
			return "", false
		}
		return rel, true
	}
	return "", false
}

func moveRelUnder(rel, from, to string) (string, bool) {
	if rel == from {
		return to, true
	}
	if strings.HasPrefix(rel, from+"/") {
		return to + rel[len(from):], true
	}
	return rel, false
}

func (ps *primaryStorage) relocatedSource(src GameSource, from, to string) (GameSource, bool) {
	rel, ok := ps.storedRel(src.StorageKind, src.BackendID, src.RootPath)
	if !ok {
		return src, false
	}
	newRel, changed := moveRelUnder(rel, from, to)
	if !changed {
		return src, false
	}
	out := src
	webPrefix := normalizeObjectPrefix(src.WebPrefix)
	kind := normalizeStorageKind(src.StorageKind)
	switch ps.kind {
	case storageBackendKindLocal:
		newRoot := filepath.Join(ps.root, filepath.FromSlash(newRel))
		out.RootPath = newRoot
		if isArchiveStorageKind(kind) {
			out.WebRoot = packPathDisplay(newRoot, webPrefix)
		} else {
			relWeb, err := filepath.Rel(src.RootPath, src.WebRoot)
			if err == nil && relWeb != ".." && !strings.HasPrefix(relWeb, ".."+string(os.PathSeparator)) {
				if relWeb == "." {
					out.WebRoot = newRoot
				} else {
					out.WebRoot = filepath.Join(newRoot, relWeb)
				}
			} else {
				out.WebRoot = newRoot
			}
		}
	case storageBackendKindSMB:
		newRoot := canonicalSMBRoot(ps.backendID, newRel)
		out.RootPath = newRoot
		if isArchiveStorageKind(kind) {
			out.WebRoot = packPathDisplay(newRoot, webPrefix)
		} else {
			out.WebRoot = canonicalSMBWebRoot(ps.backendID, newRel, webPrefix)
		}
	case storageBackendKindS3:
		newKey := joinGameRel(ps.prefix, newRel)
		newRoot := canonicalS3Root(ps.bucket, newKey)
		out.RootPath = newRoot
		if isArchiveStorageKind(kind) {
			out.S3Bucket, out.S3Prefix = "", ""
			out.WebRoot = packPathDisplay(newRoot, webPrefix)
		} else {
			out.S3Bucket, out.S3Prefix = ps.bucket, newKey
			out.WebRoot = canonicalS3WebRoot(ps.bucket, newKey, webPrefix)
		}
	case storageBackendKindRemote:
		newRoot := canonicalRemoteRoot(ps.backendID, newRel)
		out.RootPath = newRoot
		if isArchiveStorageKind(kind) {
			out.WebRoot = packPathDisplay(newRoot, webPrefix)
		} else {
			out.WebRoot = canonicalRemoteWebRoot(ps.backendID, newRel, webPrefix)
		}
	}
	out.StorageKind = kind
	out.WebPrefix = webPrefix
	out.S3Prefix = normalizeObjectPrefix(out.S3Prefix)
	out.SourceKey = gameSourceKey(out.StorageKind, out.BackendID, out.RootPath, out.S3Bucket, out.S3Prefix, out.WebPrefix)
	return out, true
}

func pathRefMatches(candidate, target string) bool {
	return candidate == target || strings.HasPrefix(candidate, target+"/")
}

func (a *App) primaryPathReferences(ps *primaryStorage, rel string, excludeGameID int64) ([]string, error) {
	games, err := a.store.ListGames(true)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	seen := map[string]bool{}
	refs := []string{}
	add := func(gameID int64, name string) {
		if gameID == excludeGameID || name == "" {
			return
		}
		key := fmt.Sprintf("%d", gameID)
		if seen[key] {
			return
		}
		seen[key] = true
		refs = append(refs, name+" (#"+fmt.Sprintf("%d", gameID)+")")
	}
	for _, g := range games {
		names[g.ID] = g.Name
		relG, ok := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath)
		if ok && pathRefMatches(relG, rel) {
			add(g.ID, g.Name)
		}
	}
	sources, err := a.store.ListAllGameSources()
	if err != nil {
		return nil, err
	}
	for _, src := range sources {
		relS, ok := ps.storedRel(src.StorageKind, src.BackendID, src.RootPath)
		if ok && pathRefMatches(relS, rel) {
			add(src.GameID, names[src.GameID])
		}
	}
	sort.Strings(refs)
	return refs, nil
}

func (a *App) handleAdminPrimaryStorage(w http.ResponseWriter, r *http.Request, admin User, rest string) {
	rest = strings.Trim(rest, "/")
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			a.handlePrimaryListing(w, r)
		case http.MethodDelete:
			a.handlePrimaryDelete(w, r, admin)
		default:
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if rest == "move" && r.Method == http.MethodPost {
		a.handlePrimaryMove(w, r, admin)
		return
	}
	writeError(w, 404, "not found")
}

func writePrimaryStorageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errPrimaryStorageNotSet):
		writeError(w, 400, "未设置主存储后端")
	case errors.Is(err, errStorageBackendNotFound):
		writeError(w, 400, "存储后端不存在")
	case errors.Is(err, errStorageBackendDisabled):
		writeError(w, 400, "存储后端已停用")
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case errors.Is(err, errStorageUnavailable), isStorageUnavailable(err):
		writeError(w, 503, "无法访问该存储源")
	case errors.Is(err, errGameFileNotFound):
		writeError(w, 404, "文件或目录不存在")
	default:
		writeError(w, 400, err.Error())
	}
}

func (a *App) primaryGameAnnotation(ps *primaryStorage) map[string]Game {
	out := map[string]Game{}
	games, err := a.store.ListGames(true)
	if err != nil {
		return out
	}
	for _, g := range games {
		rel, ok := ps.storedRel(g.StorageKind, g.BackendID, g.RootPath)
		if ok && rel != "" {
			out[rel] = g
		}
	}
	return out
}

func (a *App) handlePrimaryListing(w http.ResponseWriter, r *http.Request) {
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	rel, err := ps.cleanRel(r.URL.Query().Get("path"))
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	entries, err := ps.list(ctx, rel)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	annotations := a.primaryGameAnnotation(ps)
	for i := range entries {
		if g, ok := annotations[entries[i].Path]; ok {
			entries[i].GameID = g.ID
			entries[i].GameName = g.Name
		}
	}
	res := PrimaryStorageListing{
		BackendID: ps.backendID, BackendName: ps.name, BackendKind: ps.kind,
		Path: rel, Entries: entries,
	}
	if rel != "" {
		parent := path.Dir(rel)
		if parent == "." || parent == "/" {
			parent = ""
		}
		res.Parent = parent
		res.HasParent = true
	}
	writeJSON(w, 200, map[string]any{"listing": res})
}

func (a *App) handlePrimaryDelete(w http.ResponseWriter, r *http.Request, admin User) {
	restoreEpoch := a.restoreEpoch.Load()
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	rel, err := ps.cleanRel(r.URL.Query().Get("path"))
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if rel == "" {
		writeError(w, 400, "不能删除主存储根目录")
		return
	}
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.restoreEpoch.Load() != restoreEpoch {
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	ps, err = a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	rel, err = ps.cleanRel(r.URL.Query().Get("path"))
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if rel == "" {
		writeError(w, 400, "不能删除主存储根目录")
		return
	}
	refs, err := a.primaryPathReferences(ps, rel, 0)
	if err != nil {
		writeError(w, 500, "读取游戏引用失败")
		return
	}
	if len(refs) > 0 {
		writeError(w, 409, "该路径仍被游戏使用，无法删除："+strings.Join(refs, "、"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
	defer cancel()
	if err := ps.deletePath(ctx, rel); err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	a.clearGameCaches()
	a.audit(r, &admin, "", "primary_storage_delete", "删除主存储文件："+rel)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handlePrimaryMove(w http.ResponseWriter, r *http.Request, admin User) {
	restoreEpoch := a.restoreEpoch.Load()
	ps, err := a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	from, err := ps.cleanRel(req.From)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	to, err := ps.cleanRel(req.To)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if from == "" {
		writeError(w, 400, "源路径不能为空")
		return
	}
	if to == "" {
		writeError(w, 400, "目标路径不能为空")
		return
	}
	if strings.HasPrefix(to, from+"/") {
		writeError(w, 400, "不能移动到自身或其子目录")
		return
	}
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.restoreEpoch.Load() != restoreEpoch {
		writeError(w, 409, "服务器数据已恢复，请重新发起操作")
		return
	}
	ps, err = a.resolvePrimaryStorage()
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	from, err = ps.cleanRel(req.From)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	to, err = ps.cleanRel(req.To)
	if err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if from == "" {
		writeError(w, 400, "源路径不能为空")
		return
	}
	if to == "" {
		writeError(w, 400, "目标路径不能为空")
		return
	}
	if strings.HasPrefix(to, from+"/") {
		writeError(w, 400, "不能移动到自身或其子目录")
		return
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	sources, err := a.store.ListAllGameSources()
	if err != nil {
		writeError(w, 500, "读取游戏存储源失败")
		return
	}
	activeLabels := map[string]string{}
	activeByGame := map[int64]GameSource{}
	for _, src := range sources {
		if g, ok := findGameByID(games, src.GameID); ok && src.SourceKey == gameSourceFromGame(g).SourceKey {
			activeLabels[fmt.Sprintf("%d", src.GameID)] = src.Label
			activeByGame[src.GameID] = src
		}
	}
	gameUpdates := []GameStorageLocationUpdate{}
	skippedSources := map[int64]bool{}
	for _, g := range games {
		base := gameSourceFromGame(g)
		if moved, ok := ps.relocatedSource(base, from, to); ok {
			moved.Label = activeLabels[fmt.Sprintf("%d", g.ID)]
			gameUpdates = append(gameUpdates, GameStorageLocationUpdate{
				GameID: g.ID, OldSourceKey: base.SourceKey, NewSource: moved,
			})
			if active, ok := activeByGame[g.ID]; ok {
				skippedSources[active.ID] = true
			}
		}
	}
	sourceUpdates := []GameSource{}
	for _, src := range sources {
		if skippedSources[src.ID] {
			continue
		}
		if moved, ok := ps.relocatedSource(src, from, to); ok {
			sourceUpdates = append(sourceUpdates, moved)
		}
	}
	staleCacheKeys := []string{}
	if len(gameUpdates) > 0 {
		updatedIDs := map[int64]bool{}
		for _, u := range gameUpdates {
			updatedIDs[u.GameID] = true
		}
		for _, g := range games {
			if !updatedIDs[g.ID] {
				continue
			}
			if key, _, ok := a.primaryCacheApplies(g); ok {
				staleCacheKeys = append(staleCacheKeys, key)
			}
		}
	}
	// Move only after all affected rows were read and the update plan is known;
	// database read failures must not leave the storage tree moved with stale
	// game/source paths.
	ctx, cancel := context.WithTimeout(r.Context(), a.cfg.LongOperationTimeout())
	defer cancel()
	if err := ps.movePath(ctx, from, to); err != nil {
		writePrimaryStorageError(w, err)
		return
	}
	if len(gameUpdates) > 0 || len(sourceUpdates) > 0 {
		if err := a.store.ApplyStorageLocationChanges(gameUpdates, sourceUpdates); err != nil {
			log.Printf("update game paths after primary move %s -> %s failed: %v", from, to, err)
			rollbackCtx, rollbackCancel := context.WithTimeout(context.Background(), 30*time.Second)
			if rbErr := ps.movePath(rollbackCtx, to, from); rbErr != nil {
				log.Printf("rollback primary move %s -> %s failed: %v", to, from, rbErr)
			}
			rollbackCancel()
			writeError(w, 500, "更新游戏路径失败")
			return
		}
	}
	if a.primaryCache != nil {
		for _, key := range staleCacheKeys {
			a.primaryCache.removeKey(key)
		}
	}
	a.clearGameCaches()
	a.audit(r, &admin, "", "primary_storage_move", fmt.Sprintf("%s → %s（更新 %d 个游戏）", from, to, len(gameUpdates)))
	writeJSON(w, 200, map[string]any{"ok": true, "updated_games": len(gameUpdates)})
}

func findGameByID(games []Game, id int64) (Game, bool) {
	for _, g := range games {
		if g.ID == id {
			return g, true
		}
	}
	return Game{}, false
}
