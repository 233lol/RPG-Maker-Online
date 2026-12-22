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
	"strings"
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
	abs, err := filepath.Abs(p)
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
	m := scannedMeta{}
	candidates := []struct {
		webPrefix string
		core      string
		engine    string
	}{
		{"www", "www/js/rmmz_core.js", "mz"},
		{"www", "www/js/rpg_core.js", "mv"},
		{"", "js/rmmz_core.js", "mz"},
		{"", "js/rpg_core.js", "mv"},
	}
	for _, c := range candidates {
		if gameFileExists(ctx, gfs, c.core) && gameFileExists(ctx, gfs, joinGameRel(c.webPrefix, "index.html")) {
			m.Engine = c.engine
			m.WebPrefix = c.webPrefix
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
	if b, err := gfs.ReadFile(ctx, "package.json", 1<<20); err == nil {
		b = trimBOM(b)
		_ = json.Unmarshal(b, &pkg)
	}
	var sys struct {
		GameTitle string `json:"gameTitle"`
	}
	if b, err := gfs.ReadFile(ctx, joinGameRel(m.WebPrefix, "data", "System.json"), s3HeadJSONReadLimit); err == nil {
		b = trimBOM(b)
		_ = json.Unmarshal(b, &sys)
	}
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
		"icon/icon.png",
		"icon.png",
	}
	if raw := strings.TrimSpace(pkg.Window.Icon); raw != "" {
		if p, ok := cleanGameRel(strings.ReplaceAll(raw, "\\", "/")); ok && p != "" {
			iconCandidates = append(iconCandidates, p)
		}
	}
	for _, ic := range iconCandidates {
		if ic == "" {
			continue
		}
		if gameFileExists(ctx, gfs, ic) {
			m.IconPath = ic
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
		return nil, err
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, errors.New("目录不存在")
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
		if !d.IsDir() {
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
			return filepath.SkipDir
		}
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
	})
	return out, err
}

// ScanS3Games scans an object prefix (defaulting to the configured
// RMO_S3_PREFIX) up to two directory levels deep for MV/MZ games.
func (a *App) ScanS3Games(prefix string) ([]GameCandidate, error) {
	if a.s3 == nil || !a.cfg.s3Configured() {
		return nil, errObjectStorageNotConfigured
	}
	a.s3.clearCaches()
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
	out := []GameCandidate{}
	seen := map[string]bool{}
	var walk func(p string, depth int) error
	walk = func(p string, depth int) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		if c, ok := a.buildS3CandidateCtx(ctx, p); ok {
			if !seen[c.Path] {
				seen[c.Path] = true
				out = append(out, c)
			}
			return nil
		}
		if depth >= 2 {
			return nil
		}
		listPrefix := ""
		if p != "" {
			listPrefix = p + "/"
		}
		children, err := a.s3.listChildPrefixes(ctx, bucket, listPrefix)
		if err != nil {
			return err
		}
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
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(prefix, 0); err != nil {
		return nil, err
	}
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
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(dir)), "s3://") {
		return a.registerS3Game(dir)
	}
	c, ok := a.buildCandidate(dir)
	if !ok {
		return Game{}, c, errors.New("未在该目录检测到 RPG Maker MV / MZ 游戏")
	}
	if c.Already {
		g, err := a.store.GetGame(c.GameID)
		return g, c, err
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
			RootPath:    c.Path,
			WebRoot:     filepath.Join(c.Path, filepath.FromSlash(c.WebRoot)),
			Title:       c.Title,
			Version:     c.Version,
			IconPath:    c.IconPath,
			Enabled:     true,
			StorageKind: storageKindLocal(),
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
	if normalizeStorageKind(g.StorageKind) == storageKindS3() {
		if a.s3 == nil || !a.cfg.s3Configured() {
			return g, errObjectStorageNotConfigured
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.s3.Check(ctx); err != nil {
			return g, fmt.Errorf("%w: %v", errStorageUnavailable, err)
		}
		a.s3.clearCaches()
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
