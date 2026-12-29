package app

import (
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

type GameCandidate struct {
	Path               string `json:"path"`
	Name               string `json:"name"`
	Engine             string `json:"engine"`
	WebRoot            string `json:"web_root"`
	Title              string `json:"title"`
	Version            string `json:"version"`
	IconPath           string `json:"icon_path"`
	HasIcon            bool   `json:"has_icon"`
	Already            bool   `json:"already"`
	Changed            bool   `json:"changed,omitempty"`
	GameID             int64  `json:"game_id,omitempty"`
	GameKey            string `json:"game_key,omitempty"`
	Directory          string `json:"directory"`
	StorageKind        string `json:"storage_kind,omitempty"`
	S3Bucket           string `json:"s3_bucket,omitempty"`
	S3Prefix           string `json:"s3_prefix,omitempty"`
	StorageBackendID   int64  `json:"storage_backend_id,omitempty"`
	StorageBackendName string `json:"storage_backend_name,omitempty"`
	DuplicateGameID    int64  `json:"duplicate_game_id,omitempty"`
	DuplicateName      string `json:"duplicate_name,omitempty"`
	DuplicateKey       string `json:"duplicate_key,omitempty"`
}

type scannedMeta struct {
	Engine    string
	WebPrefix string
	Title     string
	Version   string
	Name      string
	IconPath  string
	HasIcon   bool
	Directory string
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(normalizeLocalPathInput(p))
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return filepath.Clean(abs), nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func gameFileExists(ctx context.Context, gfs gameFS, rel string) bool {
	info, err := gfs.Stat(ctx, rel)
	return err == nil && info.Size >= 0
}

func displayWebRoot(webPrefix string) string {
	if webPrefix == "" {
		return "."
	}
	return webPrefix
}

func webPrefixFromWebRoot(webRoot string) string {
	if webRoot == "" || webRoot == "." {
		return ""
	}
	return normalizeObjectPrefix(webRoot)
}

// detectGameFS inspects a game root through a storage backend. It reports the
// engine, relative web root prefix and best-effort metadata read from
// package.json / System.json and icon candidates.
func detectGameFS(ctx context.Context, gfs gameFS, directoryName string) (scannedMeta, bool) {
	return detectGameFSAtRoot(ctx, gfs, directoryName, "")
}

// detectGameFSAtRoot is detectGameFS with an optional archive wrapper prefix
// (for direct .tar reading where the archive may contain GameName/www/...).
func detectGameFSAtRoot(ctx context.Context, gfs gameFS, directoryName, rootPrefix string) (scannedMeta, bool) {
	rootPrefix = normalizeObjectPrefix(rootPrefix)
	m := scannedMeta{}
	type engineCandidate struct {
		webPrefix string
		core      string
		engine    string
	}
	candidates := []engineCandidate{
		{"www", "www/js/rmmz_core.js", "mz"},
		{"www", "www/js/rpg_core.js", "mv"},
		{"", "js/rmmz_core.js", "mz"},
		{"", "js/rpg_core.js", "mv"},
	}
	matches := make([]bool, len(candidates))
	var probeWG sync.WaitGroup
	for i := range candidates {
		c := candidates[i]
		probeWG.Add(1)
		go func(i int, c engineCandidate) {
			defer probeWG.Done()
			coreRel := joinGameRel(rootPrefix, c.core)
			indexRel := joinGameRel(rootPrefix, c.webPrefix, "index.html")
			matches[i] = gameFileExists(ctx, gfs, coreRel) && gameFileExists(ctx, gfs, indexRel)
		}(i, c)
	}
	probeWG.Wait()
	for i, ok := range matches {
		if ok {
			m.Engine = candidates[i].engine
			m.WebPrefix = joinGameRel(rootPrefix, candidates[i].webPrefix)
			break
		}
	}
	if m.Engine == "" {
		return m, false
	}
	m.Directory = directoryName
	m.Title = directoryName
	m.Name = directoryName

	type pkgJSON struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Window  struct {
			Title string `json:"title"`
			Icon  string `json:"icon"`
		} `json:"window"`
	}
	var pkg pkgJSON
	var sys struct {
		GameTitle string `json:"gameTitle"`
	}
	var metaWG sync.WaitGroup
	metaWG.Add(2)
	go func() {
		defer metaWG.Done()
		if b, err := gfs.ReadFile(ctx, joinGameRel(rootPrefix, "package.json"), 1<<20); err == nil {
			b = trimBOM(b)
			_ = json.Unmarshal(b, &pkg)
		}
	}()
	go func() {
		defer metaWG.Done()
		if b, err := gfs.ReadFile(ctx, joinGameRel(m.WebPrefix, "data", "System.json"), s3HeadJSONReadLimit); err == nil {
			b = trimBOM(b)
			_ = json.Unmarshal(b, &sys)
		}
	}()
	metaWG.Wait()
	switch {
	case strings.TrimSpace(sys.GameTitle) != "":
		m.Name = strings.TrimSpace(sys.GameTitle)
	case strings.TrimSpace(pkg.Window.Title) != "":
		m.Name = strings.TrimSpace(pkg.Window.Title)
	case pkg.Name != "":
		m.Name = pkg.Name
	}
	m.Title = m.Name
	m.Version = pkg.Version
	if m.Version == "" {
		m.Version = "1.0.0"
	}
	iconCandidates := []string{
		joinGameRel(m.WebPrefix, "icon", "icon.png"),
		joinGameRel(m.WebPrefix, "icon.png"),
		joinGameRel(rootPrefix, "icon", "icon.png"),
		joinGameRel(rootPrefix, "icon.png"),
		"icon/icon.png",
		"icon.png",
	}
	if raw := strings.TrimSpace(pkg.Window.Icon); raw != "" {
		if p, ok := cleanGameRel(strings.ReplaceAll(raw, "\\", "/")); ok && p != "" {
			iconCandidates = append(iconCandidates, p)
		}
	}
	iconFound := make([]bool, len(iconCandidates))
	var iconWG sync.WaitGroup
	for i, ic := range iconCandidates {
		if ic == "" {
			continue
		}
		iconWG.Add(1)
		go func(i int, ic string) {
			defer iconWG.Done()
			iconFound[i] = gameFileExists(ctx, gfs, ic)
		}(i, ic)
	}
	iconWG.Wait()
	for i, ok := range iconFound {
		if ok {
			m.IconPath = iconCandidates[i]
			m.HasIcon = true
			break
		}
	}
	return m, true
}

func trimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

func (a *App) buildCandidate(dir string) (GameCandidate, bool) {
	root, err := canonicalPath(dir)
	if err != nil {
		return GameCandidate{}, false
	}
	st, err := os.Stat(root)
	if err != nil {
		return GameCandidate{}, false
	}
	if st.Mode().IsRegular() {
		switch directArchiveKindForPath(root) {
		case storageKindPack():
			return a.buildPackCandidate(root)
		case storageKindTar(), storageKindZip(), storageKind7z():
			return a.buildDirectArchiveCandidate(root, directArchiveKindForPath(root))
		}
		return GameCandidate{}, false
	}
	if !st.IsDir() {
		return GameCandidate{}, false
	}
	meta, ok := detectGameFS(context.Background(), newLocalGameFS(root, ""), filepath.Base(root))
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        root,
		Name:        meta.Name,
		Engine:      meta.Engine,
		WebRoot:     displayWebRoot(meta.WebPrefix),
		Title:       meta.Title,
		Version:     meta.Version,
		IconPath:    meta.IconPath,
		HasIcon:     meta.HasIcon,
		Directory:   meta.Directory,
		StorageKind: storageKindLocal(),
	}
	if g, err := a.store.GetGameByRoot(root); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) buildPackCandidate(root string) (GameCandidate, bool) {
	gfs := newPackGameFS(newLocalPackSource(root), a.packCache, "", 0)
	meta, ok := detectGameFS(context.Background(), gfs, filepath.Base(root))
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        root,
		Name:        meta.Name,
		Engine:      meta.Engine,
		WebRoot:     displayWebRoot(meta.WebPrefix),
		Title:       meta.Title,
		Version:     meta.Version,
		IconPath:    meta.IconPath,
		HasIcon:     meta.HasIcon,
		Directory:   meta.Directory,
		StorageKind: storageKindPack(),
	}
	if g, err := a.store.GetGameByRoot(root); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) buildDirectArchiveCandidate(root, kind string) (GameCandidate, bool) {
	kind = normalizeStorageKind(kind)
	gfs := newArchiveGameFSForKind(kind, newLocalPackSource(root), a.packCache, "", 0)
	meta, ok, err := detectDirectArchiveGameFS(context.Background(), gfs, filepath.Base(root))
	if err != nil || !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        root,
		Name:        meta.Name,
		Engine:      meta.Engine,
		WebRoot:     displayWebRoot(meta.WebPrefix),
		Title:       meta.Title,
		Version:     meta.Version,
		IconPath:    meta.IconPath,
		HasIcon:     meta.HasIcon,
		Directory:   meta.Directory,
		StorageKind: kind,
	}
	if g, err := a.store.GetGameByRoot(root); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) buildS3DirectArchiveCandidateTarget(ctx context.Context, target *s3Target, bucket, key, kind string) (GameCandidate, bool) {
	if target == nil || target.svc == nil {
		return GameCandidate{}, false
	}
	kind = normalizeStorageKind(kind)
	rootURL := canonicalS3Root(bucket, key)
	src := newS3PackSource(target.svc, bucket, key)
	gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", a.cfg.S3CacheEntryLimit())
	meta, ok, err := detectDirectArchiveGameFS(ctx, gfs, path.Base(key))
	if err != nil || !ok {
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

func (a *App) buildS3PackCandidateTarget(ctx context.Context, target *s3Target, bucket, key string) (GameCandidate, bool) {
	if target == nil || target.svc == nil {
		return GameCandidate{}, false
	}
	rootURL := canonicalS3Root(bucket, key)
	gfs := newPackGameFS(newS3PackSource(target.svc, bucket, key), a.packCache, "", a.cfg.S3CacheEntryLimit())
	meta, ok := detectGameFS(ctx, gfs, path.Base(key))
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
		StorageKind:        storageKindPack(),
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

func (a *App) buildS3CandidateTarget(ctx context.Context, target *s3Target, bucket, prefix string) (GameCandidate, bool) {
	if target == nil || target.svc == nil {
		return GameCandidate{}, false
	}
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		bucket = target.bucket
	}
	prefix = normalizeObjectPrefix(prefix)
	rootURL := canonicalS3Root(bucket, prefix)
	dirName := path.Base(prefix)
	if prefix == "" {
		dirName = bucket
	}
	meta, ok := detectGameFS(ctx, newS3GameFS(target.svc, bucket, prefix, ""), dirName)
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
		StorageKind:        storageKindS3(),
		S3Bucket:           bucket,
		S3Prefix:           prefix,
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

func (a *App) buildSMBGameCandidate(ctx context.Context, target *smbTarget, rel string) (GameCandidate, bool) {
	if target == nil || target.svc == nil {
		return GameCandidate{}, false
	}
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	rootURL := canonicalSMBRoot(target.backendID, rel)
	dirName := path.Base(rel)
	if rel == "" {
		dirName = target.backendName
	}
	meta, ok := detectGameFS(ctx, newSMBGameFS(target.svc, rel, ""), dirName)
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
		StorageKind:        storageKindSMB(),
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

func (a *App) buildSMBArchiveCandidate(ctx context.Context, target *smbTarget, rel, kind string) (GameCandidate, bool) {
	if target == nil || target.svc == nil {
		return GameCandidate{}, false
	}
	kind = normalizeStorageKind(kind)
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	if rel == "" {
		return GameCandidate{}, false
	}
	rootURL := canonicalSMBRoot(target.backendID, rel)
	src := newSMBPackSource(target.svc, rel)
	gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", int64(localPackCacheFileLimit))
	var meta scannedMeta
	var ok bool
	var err error
	if kind == storageKindPack() {
		meta, ok = detectGameFS(ctx, newPackGameFS(src, a.packCache, "", int64(localPackCacheFileLimit)), path.Base(rel))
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
