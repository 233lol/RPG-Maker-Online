package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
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
	gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", a.cfg.s3CacheEntryLimit())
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
	gfs := newPackGameFS(newS3PackSource(target.svc, bucket, key), a.packCache, "", a.cfg.s3CacheEntryLimit())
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

func skipScanDirName(name string) bool {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, ".") {
		return true
	}
	switch low {
	case "node_modules", "www", "js", "save", "img", "audio", "data":
		return true
	}
	return false
}

// ScanGames looks for MV/MZ games in a directory tree, at most two levels deep.
func (a *App) ScanGames(rootPath string) ([]GameCandidate, error) {
	return a.scanGamesContext(context.Background(), rootPath, nil)
}

// scanGamesContext scans a directory tree for games. The optional progress
// callback receives the number of visited entries and detected candidates so
// background jobs can report progress; ctx cancels the walk.
func (a *App) scanGamesContext(ctx context.Context, rootPath string, progress func(scanned, found int)) ([]GameCandidate, error) {
	root, err := canonicalPath(rootPath)
	if err != nil {
		return nil, errors.New("目录不存在")
	}
	st, err := os.Stat(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("目录不存在")
		}
		return nil, fmt.Errorf("无法访问目录：%v", err)
	}
	if !st.IsDir() {
		return nil, errors.New("不是目录")
	}
	out := []GameCandidate{}
	seen := map[string]bool{}
	scanned := 0
	found := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		scanned++
		if progress != nil && scanned%16 == 0 {
			progress(scanned, found)
		}
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		depth := 0
		if rel != "." {
			depth = len(strings.Split(filepath.ToSlash(rel), "/"))
		}
		if depth > 2 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if depth > 0 && skipScanDirName(d.Name()) {
				return filepath.SkipDir
			}
			if c, ok := a.buildCandidate(p); ok {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
					found++
				}
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(d.Name())
		if strings.HasPrefix(low, ".") || directArchiveKindForPath(low) == "" {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if c, ok := a.buildCandidate(p); ok {
			if !seen[c.Path] {
				seen[c.Path] = true
				out = append(out, c)
				found++
			}
		}
		return nil
	})
	if progress != nil {
		progress(scanned, found)
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, err
	}
	return out, nil
}

// resolveLocalBackendScanTarget validates a local backend scan target and
// returns the resolved directory to scan.
func (a *App) resolveLocalBackendScanTarget(backendID int64, targetPath string) (string, *localBackendTarget, error) {
	target, err := a.resolveLocalBackendTarget(backendID)
	if err != nil {
		return "", nil, err
	}
	search := target.rootPath
	if raw := strings.TrimSpace(targetPath); raw != "" {
		if filepath.IsAbs(normalizeLocalPathInput(raw)) {
			search = raw
		} else {
			search = filepath.Join(target.rootPath, filepath.FromSlash(normalizeExtensionPath(raw)))
		}
		if _, ok := relativeWithinRoot(target.rootPath, search); !ok {
			return "", nil, errors.New("扫描目录必须位于该本地存储后端根目录内")
		}
	}
	resolved, err := canonicalPath(search)
	if err != nil {
		return "", nil, fmt.Errorf("无法访问目录：%v", err)
	}
	st, err := os.Stat(resolved)
	if err != nil {
		if _, rootErr := os.Stat(target.rootPath); rootErr != nil {
			return "", nil, fmt.Errorf("%w: %v", errStorageUnavailable, rootErr)
		}
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) {
			return "", nil, errors.New("目录不存在")
		}
		return "", nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
	}
	if !st.IsDir() {
		return "", nil, errors.New("不是目录")
	}
	return resolved, target, nil
}

const s3ScanWorkers = 8

// ScanS3Games scans the environment-configured S3 backend.
func (a *App) ScanS3Games(prefix string) ([]GameCandidate, error) {
	return a.ScanS3BackendGames(0, prefix)
}

// ScanS3BackendGames scans an object prefix (defaulting to the backend's
// configured prefix) up to two directory levels deep for MV/MZ games and
// archives. backendID 0 selects the environment-configured S3 backend.
func (a *App) ScanS3BackendGames(backendID int64, prefix string) ([]GameCandidate, error) {
	return a.scanS3BackendGamesContext(context.Background(), backendID, prefix, nil)
}

func (a *App) scanS3BackendGamesContext(parent context.Context, backendID int64, prefix string, progress func(scanned, found int)) ([]GameCandidate, error) {
	target, err := a.resolveS3Target(backendID)
	if err != nil {
		return nil, err
	}
	return a.scanS3TargetGamesContext(parent, target, prefix, progress)
}

// resolveS3ScanPrefix validates and normalizes an S3 scan prefix against the
// target's configured default prefix.
func resolveS3ScanPrefix(target *s3Target, prefix string) (string, error) {
	cfgPrefix := target.defaultPrefix
	raw := strings.TrimSpace(prefix)
	if strings.HasPrefix(strings.ToLower(raw), "s3://") {
		bucket, p, ok := parseS3Ref(raw)
		if !ok || !strings.EqualFold(bucket, target.bucket) {
			return "", errors.New("对象存储地址无效或与配置的桶不一致")
		}
		raw = p
	}
	prefix = normalizeObjectPrefix(raw)
	if cfgPrefix != "" {
		if prefix == "" {
			prefix = cfgPrefix
		} else if prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
			return "", errors.New("扫描前缀必须位于 RMO_S3_PREFIX 范围内")
		}
	}
	return prefix, nil
}

func (a *App) scanS3TargetGames(target *s3Target, prefix string) ([]GameCandidate, error) {
	return a.scanS3TargetGamesContext(context.Background(), target, prefix, nil)
}

func (a *App) scanS3TargetGamesContext(parent context.Context, target *s3Target, prefix string, progress func(scanned, found int)) ([]GameCandidate, error) {
	// A read-only scan must not evict hot serving caches for running games.
	// Clearing negative lookups lets newly added objects be discovered.
	target.svc.clearMissingCache()
	prefix, err := resolveS3ScanPrefix(target, prefix)
	if err != nil {
		return nil, err
	}
	bucket := target.bucket
	ctx, cancel := scanContextWithTimeout(parent, 60*time.Second)
	defer cancel()
	type scanNodeResult struct {
		candidate GameCandidate
		ok        bool
		children  []string
		packs     []GameCandidate
		tars      []GameCandidate
		zips      []GameCandidate
		sevens    []GameCandidate
		err       error
	}
	runLevel := func(nodes []string, depth int) ([]scanNodeResult, error) {
		results := make([]scanNodeResult, len(nodes))
		workers := s3ScanWorkers
		if len(nodes) < workers {
			workers = len(nodes)
		}
		if workers < 1 {
			workers = 1
		}
		jobs := make(chan int)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					p := nodes[idx]
					if err := ctx.Err(); err != nil {
						results[idx].err = fmt.Errorf("%w: %v", errStorageUnavailable, err)
						continue
					}
					if c, ok := a.buildS3CandidateTarget(ctx, target, bucket, p); ok {
						results[idx].candidate = c
						results[idx].ok = true
						continue
					}
					if depth >= 2 {
						continue
					}
					listPrefix := ""
					if p != "" {
						listPrefix = p + "/"
					}
					listing, err := target.svc.listChildPrefixesAndArchives(ctx, bucket, listPrefix)
					if err != nil {
						results[idx].err = err
						continue
					}
					children := listing.Prefixes
					if len(listing.Packs) > 0 {
						packs := make([]GameCandidate, 0, len(listing.Packs))
						for _, key := range listing.Packs {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3PackCandidateTarget(ctx, target, bucket, key); ok {
								packs = append(packs, c)
							}
						}
						results[idx].packs = packs
					}
					if len(listing.Tars) > 0 {
						tars := make([]GameCandidate, 0, len(listing.Tars))
						for _, key := range listing.Tars {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKindTar()); ok {
								tars = append(tars, c)
							}
						}
						results[idx].tars = tars
					}
					if len(listing.Zips) > 0 {
						zips := make([]GameCandidate, 0, len(listing.Zips))
						for _, key := range listing.Zips {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKindZip()); ok {
								zips = append(zips, c)
							}
						}
						results[idx].zips = zips
					}
					if len(listing.Sevens) > 0 {
						sevens := make([]GameCandidate, 0, len(listing.Sevens))
						for _, key := range listing.Sevens {
							if ctx.Err() != nil {
								break
							}
							if c, ok := a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, storageKind7z()); ok {
								sevens = append(sevens, c)
							}
						}
						results[idx].sevens = sevens
					}
					filtered := make([]string, 0, len(children))
					for _, child := range children {
						rel := child
						if p != "" {
							if !strings.HasPrefix(child, p+"/") {
								continue
							}
							rel = strings.TrimPrefix(child, p+"/")
						}
						if rel == "" || strings.Contains(rel, "/") {
							continue
						}
						if skipScanDirName(rel) {
							continue
						}
						filtered = append(filtered, child)
					}
					results[idx].children = filtered
				}
			}()
		}
		for i := range nodes {
			select {
			case <-ctx.Done():
				close(jobs)
				wg.Wait()
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, ctx.Err())
			case jobs <- i:
			}
		}
		close(jobs)
		wg.Wait()
		return results, nil
	}
	out := []GameCandidate{}
	seen := map[string]bool{}
	pending := []string{prefix}
	scanned := 0
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		results, err := runLevel(pending, depth)
		if err != nil {
			return nil, err
		}
		scanned += len(pending)
		var next []string
		for _, res := range results {
			if res.err != nil {
				return nil, res.err
			}
			for _, pc := range res.packs {
				if !seen[pc.Path] {
					seen[pc.Path] = true
					out = append(out, pc)
				}
			}
			for _, tc := range res.tars {
				if !seen[tc.Path] {
					seen[tc.Path] = true
					out = append(out, tc)
				}
			}
			for _, zc := range res.zips {
				if !seen[zc.Path] {
					seen[zc.Path] = true
					out = append(out, zc)
				}
			}
			for _, sc := range res.sevens {
				if !seen[sc.Path] {
					seen[sc.Path] = true
					out = append(out, sc)
				}
			}
			if res.ok {
				if !seen[res.candidate.Path] {
					seen[res.candidate.Path] = true
					out = append(out, res.candidate)
				}
				continue
			}
			if depth < 2 {
				next = append(next, res.children...)
			}
		}
		pending = next
		if progress != nil {
			progress(scanned, len(out))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ScanLocalBackendGames scans a configured local-directory backend (optionally
// a subdirectory relative to its root, or an absolute path inside the root).
func (a *App) ScanLocalBackendGames(backendID int64, targetPath string) ([]GameCandidate, error) {
	resolved, target, err := a.resolveLocalBackendScanTarget(backendID, targetPath)
	if err != nil {
		return nil, err
	}
	return a.scanLocalBackendGamesResolved(context.Background(), resolved, target, nil)
}

func (a *App) scanLocalBackendGamesResolved(ctx context.Context, resolved string, target *localBackendTarget, progress func(scanned, found int)) ([]GameCandidate, error) {
	cands, err := a.scanGamesContext(ctx, resolved, progress)
	if err != nil {
		return nil, err
	}
	for i := range cands {
		cands[i].StorageBackendID = target.backendID
		cands[i].StorageBackendName = target.backendName
	}
	return cands, nil
}

// ScanSMBBackendGames scans an SMB backend's base path (and optional
// subdirectory) up to two directory levels deep for MV/MZ games and archives.
func (a *App) ScanSMBBackendGames(backendID int64, rel string) ([]GameCandidate, error) {
	return a.scanSMBBackendGamesContext(context.Background(), backendID, rel, nil)
}

func (a *App) scanSMBBackendGamesContext(parent context.Context, backendID int64, rel string, progress func(scanned, found int)) ([]GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(rel)
	if isSMBRootPath(raw) {
		refID, p, ok := parseSMBRef(raw)
		if !ok || refID != backendID {
			return nil, errors.New("无效的 SMB 地址或与存储后端不匹配")
		}
		rel = p
	} else {
		rel = strings.Trim(normalizeExtensionPath(raw), "/")
	}
	ctx, cancel := scanContextWithTimeout(parent, 60*time.Second)
	defer cancel()
	out := []GameCandidate{}
	seen := map[string]bool{}
	pending := []string{rel}
	scanned := 0
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		next := []string{}
		for _, node := range pending {
			if err := ctx.Err(); err != nil {
				if ctxErr := parent.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				return nil, fmt.Errorf("%w: %v", errStorageUnavailable, err)
			}
			scanned++
			if progress != nil {
				progress(scanned, len(out))
			}
			if c, ok := a.buildSMBGameCandidate(ctx, target, node); ok {
				if !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
				continue
			}
			entries, err := target.svc.List(ctx, node)
			if err != nil {
				if storageErrorIsNotFound(err) {
					continue
				}
				return nil, err
			}
			for _, entry := range entries {
				if entry.IsDir {
					if skipScanDirName(entry.Name) {
						continue
					}
					if depth < 2 {
						next = append(next, joinGameRel(node, entry.Name))
					}
					continue
				}
				kind := directArchiveKindForPath(entry.Name)
				if kind == "" {
					continue
				}
				child := joinGameRel(node, entry.Name)
				if c, ok := a.buildSMBArchiveCandidate(ctx, target, child, kind); ok && !seen[c.Path] {
					seen[c.Path] = true
					out = append(out, c)
				}
			}
		}
		pending = next
	}
	if progress != nil {
		progress(scanned, len(out))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func randomGameKey() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 7)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return "g" + string(b)
}

var saveNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,127}$`)

func validSaveName(name string) bool {
	if name == "" || len(name) > 512 || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	segments := strings.Split(name, "/")
	if len(segments) > 8 {
		return false
	}
	for _, seg := range segments {
		if seg == "." || seg == ".." || !saveNameRe.MatchString(seg) {
			return false
		}
	}
	return true
}

// RegisterGame registers a game directory (or an s3://bucket/prefix object
// location) without touching any file inside it.
func (a *App) RegisterGame(dir string) (Game, GameCandidate, error) {
	return a.RegisterGameWithBackend(dir, 0)
}

// RegisterGameWithBackend registers a local path, an s3:// reference using
// backendID (0 = environment-configured S3), or an smb:// reference.
func (a *App) RegisterGameWithBackend(dir string, backendID int64) (Game, GameCandidate, error) {
	trimmed := strings.TrimSpace(dir)
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "s3://") {
		kind := directArchiveKindForPath(trimmed)
		switch kind {
		case storageKindPack():
			return a.registerS3ArchiveGameBackend(trimmed, storageKindPack(), backendID)
		case storageKindTar(), storageKindZip(), storageKind7z():
			return a.registerS3ArchiveGameBackend(trimmed, kind, backendID)
		default:
			return a.registerS3GameBackend(trimmed, backendID)
		}
	}
	if strings.HasPrefix(low, "smb://") {
		refID, rel, ok := parseSMBRef(trimmed)
		if !ok || rel == "" {
			return Game{}, GameCandidate{}, errors.New("无效的 SMB 存储地址")
		}
		if backendID > 0 && backendID != refID {
			return Game{}, GameCandidate{}, errors.New("SMB 存储地址与所选存储后端不匹配")
		}
		if kind := directArchiveKindForPath(rel); kind != "" {
			return a.registerSMBArchiveGame(refID, rel, kind)
		}
		return a.registerSMBGame(refID, rel)
	}
	var localBackendID int64
	var localBackendName string
	var localBackendRoot string
	if backendID > 0 {
		target, err := a.resolveLocalBackendTarget(backendID)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		root, err := canonicalPath(target.rootPath)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		input, err := canonicalPath(trimmed)
		if err != nil {
			return Game{}, GameCandidate{}, err
		}
		if _, ok := relativeWithinRoot(root, input); !ok {
			return Game{}, GameCandidate{}, errors.New("游戏目录必须位于该本地存储后端根目录内")
		}
		localBackendID, localBackendName, localBackendRoot = target.backendID, target.backendName, root
	}
	c, ok := a.buildCandidate(dir)
	if !ok {
		return Game{}, c, errors.New("未在该目录或压缩包中检测到 RPG Maker MV / MZ 游戏")
	}
	if localBackendID > 0 {
		if _, ok := relativeWithinRoot(localBackendRoot, c.Path); !ok {
			return Game{}, c, errors.New("游戏目录必须位于该本地存储后端根目录内")
		}
		c.StorageBackendID = localBackendID
		c.StorageBackendName = localBackendName
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	kind := normalizeStorageKind(c.StorageKind)
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := c.Path
	webRoot := filepath.Join(c.Path, filepath.FromSlash(c.WebRoot))
	if isArchiveStorageKind(kind) {
		webRoot = packPathDisplay(rootPath, webPrefix)
	}
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     webRoot,
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: kind,
			BackendID:   localBackendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	// For API callers "Already" distinguishes pre-existing registrations, so a
	// freshly created game is returned with Already=false.
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerS3ArchiveGameBackend(ref, kind string, backendID int64) (Game, GameCandidate, error) {
	kind = normalizeStorageKind(kind)
	bucket, key, ok := parseS3Ref(ref)
	if !ok || key == "" {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	target, targetErr := a.resolveS3Target(backendID)
	if targetErr != nil {
		return Game{}, GameCandidate{}, targetErr
	}
	if !strings.EqualFold(bucket, target.bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := target.defaultPrefix
	if cfgPrefix != "" && key != cfgPrefix && !strings.HasPrefix(key, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var c GameCandidate
	var found bool
	if normalizeStorageKind(kind) == storageKindPack() {
		c, found = a.buildS3PackCandidateTarget(ctx, target, bucket, key)
	} else {
		c, found = a.buildS3DirectArchiveCandidateTarget(ctx, target, bucket, key, kind)
	}
	if !found {
		return Game{}, c, errors.New("未在该对象检测到 RPG Maker MV / MZ 游戏压缩包")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalS3Root(bucket, key)
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		keyVal := randomGameKey()
		if _, e := a.store.GetGameByKey(keyVal); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         keyVal,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     packPathDisplay(rootPath, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: kind,
			BackendID:   target.backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerS3GameBackend(ref string, backendID int64) (Game, GameCandidate, error) {
	bucket, prefix, ok := parseS3Ref(ref)
	if !ok {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	target, targetErr := a.resolveS3Target(backendID)
	if targetErr != nil {
		return Game{}, GameCandidate{}, targetErr
	}
	if !strings.EqualFold(bucket, target.bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := target.defaultPrefix
	if cfgPrefix != "" && prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, ok := a.buildS3CandidateTarget(ctx, target, bucket, prefix)
	if !ok {
		return Game{}, c, errors.New("未在该对象前缀检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	var g Game
	var err error
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    canonicalS3Root(bucket, prefix),
			WebRoot:     canonicalS3WebRoot(bucket, prefix, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKindS3(),
			BackendID:   target.backendID,
			S3Bucket:    bucket,
			S3Prefix:    prefix,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerSMBGame(backendID int64, rel string) (Game, GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	c, ok := a.buildSMBGameCandidate(ctx, target, rel)
	if !ok {
		return Game{}, c, errors.New("未在该 SMB 目录检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalSMBRoot(backendID, rel)
	var g Game
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     canonicalSMBWebRoot(backendID, rel, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKindSMB(),
			BackendID:   backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

func (a *App) registerSMBArchiveGame(backendID int64, rel, kind string) (Game, GameCandidate, error) {
	target, err := a.resolveSMBTarget(backendID)
	if err != nil {
		return Game{}, GameCandidate{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rel = strings.Trim(normalizeExtensionPath(rel), "/")
	c, ok := a.buildSMBArchiveCandidate(ctx, target, rel, kind)
	if !ok {
		return Game{}, c, errors.New("未在该 SMB 文件检测到 RPG Maker MV / MZ 游戏压缩包")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
	}
	webPrefix := webPrefixFromWebRoot(c.WebRoot)
	rootPath := canonicalSMBRoot(backendID, rel)
	var g Game
	for i := 0; i < 8; i++ {
		key := randomGameKey()
		if _, e := a.store.GetGameByKey(key); e == nil {
			continue
		}
		g, err = a.store.CreateGame(Game{
			Key:         key,
			Name:        c.Name,
			Engine:      c.Engine,
			RootPath:    rootPath,
			WebRoot:     packPathDisplay(rootPath, webPrefix),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: normalizeStorageKind(kind),
			BackendID:   backendID,
			WebPrefix:   webPrefix,
			CreatedAt:   now(),
			UpdatedAt:   now(),
		})
		break
	}
	if err != nil {
		return g, c, err
	}
	c.Already = false
	c.GameID = g.ID
	c.GameKey = g.Key
	return g, c, nil
}

// RefreshGame re-reads metadata from the original game directory or S3 prefix.
func (a *App) RefreshGame(id int64) (Game, error) {
	g, err := a.store.GetGame(id)
	if err != nil {
		return g, err
	}
	if a.primaryCache != nil {
		a.primaryCache.removeForGame(id)
	}
	var meta scannedMeta
	var ok bool
	var absWeb, webPrefix string
	if isArchiveStorageKind(g.StorageKind) {
		kind := normalizeStorageKind(g.StorageKind)
		if a.packCache != nil {
			a.packCache.clear()
		}
		detectArchive := func(ctx context.Context, src packSource, dirName string) (bool, error) {
			gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", a.cfg.s3CacheEntryLimit())
			if kind == storageKindPack() {
				meta, ok = detectGameFS(ctx, gfs, dirName)
				return ok, nil
			}
			m, found, err := detectDirectArchiveGameFS(ctx, gfs, dirName)
			if err != nil {
				return false, err
			}
			meta, ok = m, found
			return found, nil
		}
		if isPackRootPath(g.RootPath) {
			target, resolveErr := a.resolveS3Target(g.BackendID)
			if resolveErr != nil {
				return g, resolveErr
			}
			bucket, key, refOK := parseS3Ref(g.RootPath)
			if !refOK || key == "" {
				return g, errors.New("对象存储压缩包地址无效")
			}
			if !strings.EqualFold(bucket, target.bucket) {
				return g, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			found, err := detectArchive(ctx, newS3PackSource(target.svc, bucket, key), path.Base(key))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("对象存储中已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalS3Root(bucket, key), webPrefix)
		} else if isSMBRootPath(g.RootPath) {
			refID, rel, refOK := parseSMBRef(g.RootPath)
			if !refOK || rel == "" {
				return g, errors.New("SMB 压缩包地址无效")
			}
			if g.BackendID > 0 && g.BackendID != refID {
				return g, fmt.Errorf("%w: smb backend mismatch", errStorageUnavailable)
			}
			target, resolveErr := a.resolveSMBTarget(refID)
			if resolveErr != nil {
				return g, resolveErr
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			found, err := detectArchive(ctx, newSMBPackSource(target.svc, rel), path.Base(rel))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("SMB 共享中已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalSMBRoot(refID, rel), webPrefix)
		} else {
			root, err := canonicalPath(g.RootPath)
			if err != nil {
				return g, errors.New("原游戏压缩包已不存在")
			}
			st, statErr := os.Stat(root)
			if statErr != nil || !st.Mode().IsRegular() {
				return g, errors.New("原游戏压缩包已不存在")
			}
			found, err := detectArchive(context.Background(), newLocalPackSource(root), filepath.Base(root))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("原压缩包中已找不到可识别的游戏文件")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(root, webPrefix)
		}
	} else if normalizeStorageKind(g.StorageKind) == storageKindS3() {
		target, resolveErr := a.resolveS3Target(g.BackendID)
		if resolveErr != nil {
			return g, resolveErr
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := target.svc.Check(ctx); err != nil {
			return g, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		bucket, prefix := g.S3Bucket, normalizeObjectPrefix(g.S3Prefix)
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
		if !strings.EqualFold(bucket, target.bucket) {
			return g, fmt.Errorf("%w: bucket mismatch", errStorageUnavailable)
		}
		target.svc.invalidatePrefix(bucket, prefix)
		dirName := path.Base(prefix)
		if prefix == "" {
			dirName = bucket
		}
		meta, ok = detectGameFS(ctx, newS3GameFS(target.svc, bucket, prefix, ""), dirName)
		if !ok {
			return g, errors.New("对象存储中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalS3WebRoot(bucket, prefix, webPrefix)
	} else if normalizeStorageKind(g.StorageKind) == storageKindSMB() {
		refID, rel, refOK := parseSMBRef(g.RootPath)
		if !refOK {
			return g, errors.New("SMB 游戏地址无效")
		}
		backendID := g.BackendID
		if backendID <= 0 {
			backendID = refID
		} else if backendID != refID {
			return g, fmt.Errorf("%w: smb backend mismatch", errStorageUnavailable)
		}
		target, resolveErr := a.resolveSMBTarget(backendID)
		if resolveErr != nil {
			return g, resolveErr
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := target.svc.Check(ctx); err != nil {
			return g, err
		}
		dirName := path.Base(rel)
		if rel == "" {
			dirName = target.backendName
		}
		meta, ok = detectGameFS(ctx, newSMBGameFS(target.svc, rel, ""), dirName)
		if !ok {
			return g, errors.New("SMB 共享中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalSMBWebRoot(backendID, rel, webPrefix)
	} else {
		root, err := canonicalPath(g.RootPath)
		if err != nil {
			return g, errors.New("原目录中已找不到可识别的游戏文件")
		}
		if g.BackendID > 0 || isSMBLocalPath(g.RootPath) {
			if st, statErr := os.Stat(root); statErr != nil || !st.IsDir() {
				return g, fmt.Errorf("%w: %v", errStorageUnavailable, statErr)
			}
		}
		meta, ok = detectGameFS(context.Background(), newLocalGameFS(root, ""), filepath.Base(root))
		if !ok {
			return g, errors.New("原目录中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = filepath.Join(root, filepath.FromSlash(webPrefix))
	}
	name := g.Name
	desc := g.Description
	tags := g.Tags
	enabled := g.Enabled
	if name == "" || name == g.Title {
		name = meta.Name
	}
	if err := a.store.UpdateGameMeta(id, name, meta.Title, meta.Version, meta.IconPath, desc, tags, enabled); err != nil {
		return g, err
	}
	if err := a.store.UpdateGameScanMeta(id, absWeb, webPrefix, metaJSON(map[string]any{"has_icon": meta.HasIcon})); err != nil {
		return g, err
	}
	return a.store.GetGame(id)
}
