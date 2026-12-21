package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type GameCandidate struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Engine    string `json:"engine"`
	WebRoot   string `json:"web_root"`
	Title     string `json:"title"`
	Version   string `json:"version"`
	IconPath  string `json:"icon_path"`
	HasIcon   bool   `json:"has_icon"`
	Already   bool   `json:"already"`
	GameID    int64  `json:"game_id,omitempty"`
	GameKey   string `json:"game_key,omitempty"`
	Directory string `json:"directory"`
}

type scannedMeta struct {
	Engine    string
	WebRoot   string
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

// detectGame inspects a directory that may be an RPG Maker MV/MZ game root.
func detectGame(dir string) (scannedMeta, bool) {
	m := scannedMeta{}
	candidates := []struct {
		webRoot string
		core    string
		engine  string
	}{
		{filepath.Join(dir, "www"), filepath.Join(dir, "www", "js", "rmmz_core.js"), "mz"},
		{filepath.Join(dir, "www"), filepath.Join(dir, "www", "js", "rpg_core.js"), "mv"},
		{dir, filepath.Join(dir, "js", "rmmz_core.js"), "mz"},
		{dir, filepath.Join(dir, "js", "rpg_core.js"), "mv"},
	}
	for _, c := range candidates {
		if fileExists(c.core) && fileExists(filepath.Join(c.webRoot, "index.html")) {
			m.Engine = c.engine
			m.WebRoot = c.webRoot
			break
		}
	}
	if m.Engine == "" {
		return m, false
	}
	m.Directory = filepath.Base(dir)
	m.Title = m.Directory
	m.Name = m.Directory

	type pkgJSON struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Window  struct {
			Title string `json:"title"`
			Icon  string `json:"icon"`
		} `json:"window"`
	}
	var pkg pkgJSON
	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		b = trimBOM(b)
		_ = json.Unmarshal(b, &pkg)
	}
	var sys struct {
		GameTitle string `json:"gameTitle"`
	}
	if b, err := os.ReadFile(filepath.Join(m.WebRoot, "data", "System.json")); err == nil {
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
		filepath.Join(m.WebRoot, "icon", "icon.png"),
		filepath.Join(m.WebRoot, "icon.png"),
		filepath.Join(dir, "icon", "icon.png"),
		filepath.Join(dir, "icon.png"),
	}
	if pkg.Window.Icon != "" {
		p := filepath.Join(dir, filepath.FromSlash(pkg.Window.Icon))
		if rel, err := filepath.Rel(dir, p); err == nil && !strings.HasPrefix(rel, "..") {
			iconCandidates = append(iconCandidates, p)
		}
	}
	for _, ic := range iconCandidates {
		if st, err := os.Stat(ic); err == nil && !st.IsDir() {
			if rel, err := filepath.Rel(dir, ic); err == nil && !strings.HasPrefix(rel, "..") {
				m.IconPath = filepath.ToSlash(rel)
				m.HasIcon = true
				break
			}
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
	meta, ok := detectGame(dir)
	if !ok {
		return GameCandidate{}, false
	}
	root, err := canonicalPath(dir)
	if err != nil {
		return GameCandidate{}, false
	}
	webRel, err := filepath.Rel(root, meta.WebRoot)
	if err != nil {
		return GameCandidate{}, false
	}
	c := GameCandidate{
		Path:      root,
		Name:      meta.Name,
		Engine:    meta.Engine,
		WebRoot:   filepath.ToSlash(webRel),
		Title:     meta.Title,
		Version:   meta.Version,
		IconPath:  meta.IconPath,
		HasIcon:   meta.HasIcon,
		Directory: meta.Directory,
	}
	if g, err := a.store.GetGameByRoot(root); err == nil {
		c.Already = true
		c.GameID = g.ID
		c.GameKey = g.Key
	}
	return c, true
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
		name := strings.ToLower(d.Name())
		if depth > 0 && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "www" || name == "js" || name == "save" || name == "img" || name == "audio" || name == "data") {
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

// RegisterGame registers a game directory without touching any file inside it.
func (a *App) RegisterGame(dir string) (Game, GameCandidate, error) {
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
			Key:       key,
			Name:      c.Name,
			Engine:    c.Engine,
			RootPath:  c.Path,
			WebRoot:   filepath.Join(c.Path, filepath.FromSlash(c.WebRoot)),
			Title:     c.Title,
			Version:   c.Version,
			IconPath:  c.IconPath,
			Enabled:   true,
			CreatedAt: now(),
			UpdatedAt: now(),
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

// RefreshGame re-reads metadata from the original game directory.
func (a *App) RefreshGame(id int64) (Game, error) {
	g, err := a.store.GetGame(id)
	if err != nil {
		return g, err
	}
	c, ok := a.buildCandidate(g.RootPath)
	if !ok {
		return g, errors.New("原目录中已找不到可识别的游戏文件")
	}
	absWeb := filepath.Join(g.RootPath, filepath.FromSlash(c.WebRoot))
	name := g.Name
	desc := g.Description
	tags := g.Tags
	enabled := g.Enabled
	if name == "" || name == g.Title {
		name = c.Name
	}
	if err := a.store.UpdateGameMeta(id, name, c.Title, c.Version, c.IconPath, desc, tags, enabled); err != nil {
		return g, err
	}
	// web root may have changed; store it explicitly (absolute path).
	if err := a.store.UpdateGameWebRootMeta(id, absWeb, metaJSON(map[string]any{"has_icon": c.HasIcon})); err != nil {
		return g, err
	}
	return a.store.GetGame(id)
}
