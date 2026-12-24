package main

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
	Path        string `json:"path"`
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	WebRoot     string `json:"web_root"`
	Title       string `json:"title"`
	Version     string `json:"version"`
	IconPath    string `json:"icon_path"`
	HasIcon     bool   `json:"has_icon"`
	Already     bool   `json:"already"`
	GameID      int64  `json:"game_id,omitempty"`
	GameKey     string `json:"game_key,omitempty"`
	Directory   string `json:"directory"`
	StorageKind string `json:"storage_kind,omitempty"`
	S3Bucket    string `json:"s3_bucket,omitempty"`
	S3Prefix    string `json:"s3_prefix,omitempty"`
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

func (a *App) buildTarCandidate(root string) (GameCandidate, bool) {
	return a.buildDirectArchiveCandidate(root, storageKindTar())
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

func (a *App) buildS3TarCandidateCtx(ctx context.Context, bucket, key string) (GameCandidate, bool) {
	return a.buildS3DirectArchiveCandidateCtx(ctx, bucket, key, storageKindTar())
}

func (a *App) buildS3DirectArchiveCandidateCtx(ctx context.Context, bucket, key, kind string) (GameCandidate, bool) {
	if a.s3 == nil || !a.cfg.s3Configured() {
		return GameCandidate{}, false
	}
	kind = normalizeStorageKind(kind)
	rootURL := canonicalS3Root(bucket, key)
	src := newS3PackSource(a.s3, bucket, key)
	gfs := newArchiveGameFSForKind(kind, src, a.packCache, "", a.cfg.s3CacheEntryLimit())
	meta, ok, err := detectDirectArchiveGameFS(ctx, gfs, path.Base(key))
	if err != nil || !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        rootURL,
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
	if g, err := a.store.GetGameByRoot(rootURL); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) buildS3PackCandidateCtx(ctx context.Context, bucket, key string) (GameCandidate, bool) {
	if a.s3 == nil || !a.cfg.s3Configured() {
		return GameCandidate{}, false
	}
	rootURL := canonicalS3Root(bucket, key)
	gfs := newPackGameFS(newS3PackSource(a.s3, bucket, key), a.packCache, "", a.cfg.s3CacheEntryLimit())
	meta, ok := detectGameFS(ctx, gfs, path.Base(key))
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        rootURL,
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
	if g, err := a.store.GetGameByRoot(rootURL); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
}

func (a *App) buildS3CandidateCtx(ctx context.Context, prefix string) (GameCandidate, bool) {
	if a.s3 == nil || !a.cfg.s3Configured() {
		return GameCandidate{}, false
	}
	bucket := a.cfg.S3Bucket
	prefix = normalizeObjectPrefix(prefix)
	rootURL := canonicalS3Root(bucket, prefix)
	dirName := path.Base(prefix)
	if prefix == "" {
		dirName = bucket
	}
	meta, ok := detectGameFS(ctx, newS3GameFS(a.s3, bucket, prefix, ""), dirName)
	if !ok {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:        rootURL,
		Name:        meta.Name,
		Engine:      meta.Engine,
		WebRoot:     displayWebRoot(meta.WebPrefix),
		Title:       meta.Title,
		Version:     meta.Version,
		IconPath:    meta.IconPath,
		HasIcon:     meta.HasIcon,
		Directory:   meta.Directory,
		StorageKind: storageKindS3(),
		S3Bucket:    bucket,
		S3Prefix:    prefix,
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
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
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
			}
		}
		return nil
	})
	return out, err
}

const s3ScanWorkers = 8

// ScanS3Games scans an object prefix (defaulting to the configured
// RMO_S3_PREFIX) up to two directory levels deep for MV/MZ games.
func (a *App) ScanS3Games(prefix string) ([]GameCandidate, error) {
	if a.s3 == nil || !a.cfg.s3Configured() {
		return nil, errObjectStorageNotConfigured
	}
	// A read-only scan must not evict hot serving caches for running games.
	// Clearing negative lookups lets newly added objects be discovered.
	a.s3.clearMissingCache()
	cfgPrefix := normalizeObjectPrefix(a.cfg.S3Prefix)
	raw := strings.TrimSpace(prefix)
	if strings.HasPrefix(strings.ToLower(raw), "s3://") {
		bucket, p, ok := parseS3Ref(raw)
		if !ok || !strings.EqualFold(bucket, a.cfg.S3Bucket) {
			return nil, errors.New("对象存储地址无效或与配置的桶不一致")
		}
		raw = p
	}
	prefix = normalizeObjectPrefix(raw)
	if cfgPrefix != "" {
		if prefix == "" {
			prefix = cfgPrefix
		} else if prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
			return nil, errors.New("扫描前缀必须位于 RMO_S3_PREFIX 范围内")
		}
	}
	bucket := a.cfg.S3Bucket
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
					if c, ok := a.buildS3CandidateCtx(ctx, p); ok {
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
					listing, err := a.s3.listChildPrefixesAndArchives(ctx, bucket, listPrefix)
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
							if c, ok := a.buildS3PackCandidateCtx(ctx, bucket, key); ok {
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
							if c, ok := a.buildS3DirectArchiveCandidateCtx(ctx, bucket, key, storageKindTar()); ok {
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
							if c, ok := a.buildS3DirectArchiveCandidateCtx(ctx, bucket, key, storageKindZip()); ok {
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
							if c, ok := a.buildS3DirectArchiveCandidateCtx(ctx, bucket, key, storageKind7z()); ok {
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
	for depth := 0; depth <= 2 && len(pending) > 0; depth++ {
		results, err := runLevel(pending, depth)
		if err != nil {
			return nil, err
		}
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
	trimmed := strings.TrimSpace(dir)
	if strings.HasPrefix(strings.ToLower(trimmed), "s3://") {
		switch directArchiveKindForPath(trimmed) {
		case storageKindPack():
			return a.registerS3ArchiveGame(trimmed, storageKindPack())
		case storageKindTar(), storageKindZip(), storageKind7z():
			return a.registerS3ArchiveGame(trimmed, directArchiveKindForPath(trimmed))
		}
		return a.registerS3Game(dir)
	}
	c, ok := a.buildCandidate(dir)
	if !ok {
		return Game{}, c, errors.New("未在该目录或压缩包中检测到 RPG Maker MV / MZ 游戏")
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

func (a *App) registerS3ArchiveGame(ref, kind string) (Game, GameCandidate, error) {
	kind = normalizeStorageKind(kind)
	bucket, key, ok := parseS3Ref(ref)
	if !ok || key == "" {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	if a.s3 == nil || !a.cfg.s3Configured() {
		return Game{}, GameCandidate{}, errObjectStorageNotConfigured
	}
	if !strings.EqualFold(bucket, a.cfg.S3Bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := normalizeObjectPrefix(a.cfg.S3Prefix)
	if cfgPrefix != "" && key != cfgPrefix && !strings.HasPrefix(key, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var c GameCandidate
	var found bool
	if normalizeStorageKind(kind) == storageKindPack() {
		c, found = a.buildS3PackCandidateCtx(ctx, bucket, key)
	} else {
		c, found = a.buildS3DirectArchiveCandidateCtx(ctx, bucket, key, kind)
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

func (a *App) registerS3Game(ref string) (Game, GameCandidate, error) {
	bucket, prefix, ok := parseS3Ref(ref)
	if !ok {
		return Game{}, GameCandidate{}, errors.New("无效的对象存储地址")
	}
	if a.s3 == nil || !a.cfg.s3Configured() {
		return Game{}, GameCandidate{}, errObjectStorageNotConfigured
	}
	if !strings.EqualFold(bucket, a.cfg.S3Bucket) {
		return Game{}, GameCandidate{}, errors.New("对象存储地址必须使用配置的桶")
	}
	cfgPrefix := normalizeObjectPrefix(a.cfg.S3Prefix)
	if cfgPrefix != "" && prefix != cfgPrefix && !strings.HasPrefix(prefix, cfgPrefix+"/") {
		return Game{}, GameCandidate{}, errors.New("对象前缀必须位于 RMO_S3_PREFIX 范围内")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, ok := a.buildS3CandidateCtx(ctx, prefix)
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

// RefreshGame re-reads metadata from the original game directory or S3 prefix.
func (a *App) RefreshGame(id int64) (Game, error) {
	g, err := a.store.GetGame(id)
	if err != nil {
		return g, err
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
			if a.s3 == nil || !a.cfg.s3Configured() {
				return g, errObjectStorageNotConfigured
			}
			bucket, key, refOK := parseS3Ref(g.RootPath)
			if !refOK || key == "" {
				return g, errors.New("对象存储压缩包地址无效")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			found, err := detectArchive(ctx, newS3PackSource(a.s3, bucket, key), path.Base(key))
			if err != nil {
				return g, err
			}
			if !found {
				return g, errors.New("对象存储中已找不到可识别的游戏压缩包")
			}
			webPrefix = meta.WebPrefix
			absWeb = packPathDisplay(canonicalS3Root(bucket, key), webPrefix)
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
		if a.s3 == nil || !a.cfg.s3Configured() {
			return g, errObjectStorageNotConfigured
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.s3.Check(ctx); err != nil {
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
		a.s3.invalidatePrefix(bucket, prefix)
		dirName := path.Base(prefix)
		if prefix == "" {
			dirName = bucket
		}
		meta, ok = detectGameFS(ctx, newS3GameFS(a.s3, bucket, prefix, ""), dirName)
		if !ok {
			return g, errors.New("对象存储中已找不到可识别的游戏文件")
		}
		webPrefix = meta.WebPrefix
		absWeb = canonicalS3WebRoot(bucket, prefix, webPrefix)
	} else {
		root, err := canonicalPath(g.RootPath)
		if err != nil {
			return g, errors.New("原目录中已找不到可识别的游戏文件")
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
