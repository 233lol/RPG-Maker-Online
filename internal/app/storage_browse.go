package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type StorageBrowseEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
}

type StorageBrowseRoot struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type StorageBrowseResult struct {
	Source    string               `json:"source"`
	BackendID int64                `json:"backend_id,omitempty"`
	Path      string               `json:"path"`
	Parent    string               `json:"parent,omitempty"`
	HasParent bool                 `json:"has_parent"`
	Roots     []StorageBrowseRoot  `json:"roots,omitempty"`
	Entries   []StorageBrowseEntry `json:"entries"`
}

func sortBrowseEntries(entries []StorageBrowseEntry) {
	sort.Slice(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
}

func localBrowseRoots(libraryRoots []string) []StorageBrowseRoot {
	roots := []StorageBrowseRoot{}
	seen := map[string]bool{}
	add := func(name, p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[strings.ToLower(p)] {
			return
		}
		seen[strings.ToLower(p)] = true
		roots = append(roots, StorageBrowseRoot{Name: name, Path: p})
	}
	for _, r := range libraryRoots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		name := r
		if abs, err := canonicalPath(r); err == nil {
			r = abs
			name = filepath.Base(abs)
			if name == "" || name == "." || name == string(filepath.Separator) {
				name = abs
			}
		}
		add(name, r)
	}
	if os.PathSeparator == '\\' {
		for c := 'A'; c <= 'Z'; c++ {
			p := string(c) + `:\`
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				add(p, p)
			}
		}
	} else {
		add("/", "/")
	}
	return roots
}

func (a *App) browseLocalStorage(ctx context.Context, backendID int64, targetPath string) (StorageBrowseResult, error) {
	res := StorageBrowseResult{Source: storageBackendKindLocal, BackendID: backendID, Entries: []StorageBrowseEntry{}}
	var root string
	if backendID > 0 {
		target, err := a.resolveLocalBackendTarget(backendID)
		if err != nil {
			return res, err
		}
		root = target.rootPath
		res.Roots = []StorageBrowseRoot{{Name: target.backendName, Path: root}}
	}
	if root == "" {
		res.Roots = localBrowseRoots(a.cfg.LibraryRoots)
	}
	raw := strings.TrimSpace(targetPath)
	if raw == "" && root != "" {
		raw = root
	}
	if raw == "" {
		return res, nil
	}
	resolved, err := canonicalPath(raw)
	if err != nil {
		return res, fmt.Errorf("无法访问目录：%s", raw)
	}
	if root != "" {
		if _, ok := relativeWithinRoot(root, resolved); !ok {
			return res, errors.New("目录必须位于该本地存储后端根目录内")
		}
	}
	st, err := os.Stat(resolved)
	if err != nil {
		if root != "" {
			if _, rootErr := os.Stat(root); rootErr != nil {
				return res, fmt.Errorf("%w: %v", errStorageUnavailable, rootErr)
			}
		}
		if errors.Is(err, os.ErrNotExist) {
			return res, errors.New("目录不存在")
		}
		return res, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if !st.IsDir() {
		return res, errors.New("不是目录")
	}
	res.Path = resolved
	if root != "" {
		if _, ok := relativeWithinRoot(root, filepath.Dir(resolved)); ok && !strings.EqualFold(filepath.Clean(filepath.Dir(resolved)), filepath.Clean(resolved)) {
			res.Parent = filepath.Dir(resolved)
			res.HasParent = true
		}
	} else {
		parent := filepath.Dir(resolved)
		if !strings.EqualFold(filepath.Clean(parent), filepath.Clean(resolved)) {
			res.Parent = parent
			res.HasParent = true
		}
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return res, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		res.Entries = append(res.Entries, StorageBrowseEntry{
			Name: e.Name(), Path: filepath.Join(resolved, e.Name()), IsDir: true,
		})
	}
	sortBrowseEntries(res.Entries)
	return res, nil
}

func (a *App) browseSMBStorage(ctx context.Context, backendID int64, rel string) (StorageBrowseResult, error) {
	res := StorageBrowseResult{Source: storageBackendKindSMB, BackendID: backendID, Entries: []StorageBrowseEntry{}}
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return res, err
	}
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	entries, err := target.svc.List(ctx, rel)
	if err != nil {
		if smbIsNotFound(err) {
			return res, errors.New("目录不存在")
		}
		if errors.Is(err, errStorageUnavailable) {
			return res, err
		}
		return res, classifySMBError(err)
	}
	res.Path = rel
	if rel != "" {
		parent := path.Dir(rel)
		if parent == "." || parent == "/" {
			parent = ""
		}
		res.Parent = parent
		res.HasParent = true
	}
	for _, e := range entries {
		if !e.IsDir {
			continue
		}
		child := joinGameRel(rel, e.Name)
		res.Entries = append(res.Entries, StorageBrowseEntry{Name: e.Name, Path: child, IsDir: true})
	}
	sortBrowseEntries(res.Entries)
	return res, nil
}

func (a *App) browseS3Storage(ctx context.Context, backendID int64, prefix string) (StorageBrowseResult, error) {
	res := StorageBrowseResult{Source: storageBackendKindS3, BackendID: backendID, Entries: []StorageBrowseEntry{}}
	target, err := a.resolveS3Target(backendID)
	if err != nil {
		return res, err
	}
	cfgPrefix := normalizeObjectPrefix(target.defaultPrefix)
	raw := strings.TrimSpace(prefix)
	if strings.HasPrefix(strings.ToLower(raw), "s3://") {
		bucket, p, ok := parseS3Ref(raw)
		if !ok || !strings.EqualFold(bucket, target.bucket) {
			return res, errors.New("无效的对象存储地址或与配置的桶不一致")
		}
		raw = p
	}
	current := normalizeObjectPrefix(raw)
	if cfgPrefix != "" {
		if current == "" {
			current = cfgPrefix
		} else if current != cfgPrefix && !strings.HasPrefix(current, cfgPrefix+"/") {
			return res, errors.New("目录前缀必须位于该存储后端的前缀范围内")
		}
	}
	res.Path = current
	if current != "" && current != cfgPrefix {
		parent := path.Dir(current)
		if parent == "." || parent == "/" {
			parent = ""
		}
		if cfgPrefix != "" && parent != cfgPrefix && !strings.HasPrefix(parent, cfgPrefix+"/") {
			parent = cfgPrefix
		}
		res.Parent = parent
		res.HasParent = true
	}
	listPrefix := ""
	if current != "" {
		listPrefix = current + "/"
	}
	entries, err := target.svc.ListDelimited(ctx, target.bucket, listPrefix)
	if err != nil {
		return res, err
	}
	for _, e := range entries {
		if !e.IsDir {
			continue
		}
		child := joinGameRel(current, e.Name)
		if cfgPrefix != "" && !strings.HasPrefix(child, cfgPrefix) {
			continue
		}
		res.Entries = append(res.Entries, StorageBrowseEntry{Name: e.Name, Path: child, IsDir: true})
	}
	sortBrowseEntries(res.Entries)
	return res, nil
}

func (a *App) handleAdminStorageBrowse(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	if source == "" {
		source = storageBackendKindLocal
	}
	backendID, _ := strconv.ParseInt(strings.TrimSpace(q.Get("backend_id")), 10, 64)
	if backendID < 0 {
		backendID = 0
	}
	targetPath := strings.TrimSpace(q.Get("path"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var res StorageBrowseResult
	var err error
	switch normalizeStorageBackendKind(source) {
	case storageBackendKindLocal:
		res, err = a.browseLocalStorage(ctx, backendID, targetPath)
	case storageBackendKindSMB:
		// Without an online SMB backend, SMB/UNC paths use the operating
		// system's mounted filesystem just like local scanning does.
		if backendID > 0 {
			res, err = a.browseSMBStorage(ctx, backendID, targetPath)
		} else {
			res, err = a.browseLocalStorage(ctx, 0, targetPath)
		}
	case storageBackendKindS3:
		res, err = a.browseS3Storage(ctx, backendID, targetPath)
	case storageBackendKindRemote:
		res, err = a.browseRemoteStorage(ctx, backendID, targetPath)
	default:
		// Accept the same source aliases as the scan endpoint.
		if source == "object" || source == "object_storage" || source == "storage" {
			res, err = a.browseS3Storage(ctx, backendID, targetPath)
		} else if source == "cifs" || source == "network" {
			res, err = a.browseLocalStorage(ctx, 0, targetPath)
		} else if source == "dir" || source == "directory" || source == "folder" || source == "local_dir" {
			res, err = a.browseLocalStorage(ctx, backendID, targetPath)
		} else {
			writeError(w, 400, "不支持的存储源类型")
			return
		}
	}
	if err != nil {
		a.writeStorageBrowseError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"browse": res})
}

func (a *App) writeStorageBrowseError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errObjectStorageNotConfigured):
		writeError(w, 400, "对象存储未配置")
	case errors.Is(err, errStorageBackendNotFound):
		writeError(w, 404, "存储后端不存在")
	case errors.Is(err, errStorageBackendDisabled):
		writeError(w, 400, "存储后端已停用")
	case isStorageUnavailable(err):
		log.Printf("storage browse failed: %v", err)
		writeError(w, 503, "无法访问该存储源")
	default:
		writeError(w, 400, err.Error())
	}
}
