package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
)

const (
	scanExcludeSettingKey = "scan_exclude_rules"
	scanIgnoredSettingKey = "scan_ignored_paths"
	scanRulesMaxExclude   = 200
	scanRulesMaxIgnored   = 2000
)

// GameScanRules are the persisted admin scan filters: exclude rules match a
// directory name or a slash-separated relative path prefix; ignored paths are
// exact candidate paths explicitly dismissed from scan results.
type GameScanRules struct {
	Exclude []string `json:"exclude"`
	Ignored []string `json:"ignored"`
}

type gameScanExcludeRules struct {
	pathPrefixes []string
	names        map[string]bool
}

func (s *Store) loadGameScanRules() GameScanRules {
	rules := GameScanRules{Exclude: []string{}, Ignored: []string{}}
	if raw, err := s.GetAppSetting(scanExcludeSettingKey); err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rules.Exclude)
	}
	if raw, err := s.GetAppSetting(scanIgnoredSettingKey); err == nil && strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &rules.Ignored)
	}
	if rules.Exclude == nil {
		rules.Exclude = []string{}
	}
	if rules.Ignored == nil {
		rules.Ignored = []string{}
	}
	return rules
}

func (s *Store) saveGameScanExclude(rules []string) error {
	b, _ := json.Marshal(rules)
	return s.SetAppSetting(scanExcludeSettingKey, string(b))
}

func (s *Store) addGameScanIgnored(path string) ([]string, error) {
	rules := s.loadGameScanRules()
	for _, existing := range rules.Ignored {
		if existing == path {
			return rules.Ignored, nil
		}
	}
	if len(rules.Ignored) >= scanRulesMaxIgnored {
		rules.Ignored = rules.Ignored[len(rules.Ignored)-scanRulesMaxIgnored+1:]
	}
	rules.Ignored = append(rules.Ignored, path)
	b, _ := json.Marshal(rules.Ignored)
	if err := s.SetAppSetting(scanIgnoredSettingKey, string(b)); err != nil {
		return nil, err
	}
	return rules.Ignored, nil
}

func (s *Store) removeGameScanIgnored(path string) ([]string, error) {
	rules := s.loadGameScanRules()
	out := make([]string, 0, len(rules.Ignored))
	for _, existing := range rules.Ignored {
		if existing != path {
			out = append(out, existing)
		}
	}
	b, _ := json.Marshal(out)
	if err := s.SetAppSetting(scanIgnoredSettingKey, string(b)); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeScanExcludeRules(raw []string) ([]string, error) {
	if len(raw) > scanRulesMaxExclude {
		return nil, fmt.Errorf("%w", errScanRuleTooMany)
	}
	out := []string{}
	seen := map[string]bool{}
	for _, rule := range raw {
		rule = strings.TrimSpace(strings.ReplaceAll(rule, "\\", "/"))
		rule = strings.Trim(rule, "/")
		if rule == "" {
			continue
		}
		if len(rule) > 200 {
			return nil, errScanRuleTooLong
		}
		key := strings.ToLower(rule)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, rule)
	}
	return out, nil
}

var (
	errScanRuleTooMany = fmt.Errorf("too many scan exclude rules")
	errScanRuleTooLong = fmt.Errorf("scan exclude rule is too long")
)

func compileGameScanExcludeRules(rules []string) gameScanExcludeRules {
	out := gameScanExcludeRules{names: map[string]bool{}}
	for _, rule := range rules {
		rule = strings.Trim(strings.ToLower(strings.ReplaceAll(rule, "\\", "/")), "/")
		if rule == "" {
			continue
		}
		if strings.Contains(rule, "/") {
			out.pathPrefixes = append(out.pathPrefixes, rule)
		} else {
			out.names[rule] = true
		}
	}
	return out
}

func (r gameScanExcludeRules) match(rel, directory string) bool {
	rel = strings.Trim(strings.ToLower(strings.ReplaceAll(rel, "\\", "/")), "/")
	if rel != "" {
		for _, prefix := range r.pathPrefixes {
			if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
				return true
			}
		}
		for _, seg := range strings.Split(rel, "/") {
			if r.names[seg] {
				return true
			}
		}
	}
	if directory != "" && r.names[strings.ToLower(directory)] {
		return true
	}
	return false
}

// applyGameScanRules filters scan candidates using persisted exclude rules and
// explicitly ignored candidate paths.
func (a *App) applyGameScanRules(cands []GameCandidate, scope gameScanScope) []GameCandidate {
	rules := a.store.loadGameScanRules()
	excludes := compileGameScanExcludeRules(rules.Exclude)
	ignored := make(map[string]bool, len(rules.Ignored))
	for _, p := range rules.Ignored {
		ignored[p] = true
	}
	out := make([]GameCandidate, 0, len(cands))
	for _, c := range cands {
		if ignored[c.Path] {
			continue
		}
		rel := gameCandidateScanRel(c, scope)
		if excludes.match(rel, c.Directory) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func gameCandidateScanRel(c GameCandidate, scope gameScanScope) string {
	root := strings.TrimSpace(c.Path)
	switch scope.source {
	case "s3":
		if _, key, ok := parseS3Ref(root); ok {
			if scope.s3Prefix != "" {
				key = strings.TrimPrefix(key, scope.s3Prefix)
			}
			return strings.Trim(key, "/")
		}
	case "smb":
		if _, rel, ok := parseSMBRef(root); ok {
			if scope.smbRel != "" {
				rel = strings.TrimPrefix(rel, scope.smbRel)
			}
			return strings.Trim(rel, "/")
		}
	default:
		if scope.localRoot != "" {
			if rel, ok := relativeWithinRoot(scope.localRoot, root); ok {
				return strings.Trim(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
			}
		}
		if c.Directory != "" {
			return c.Directory
		}
	}
	return path.Base(strings.ReplaceAll(root, "\\", "/"))
}

func (a *App) handleGameScanRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.store.loadGameScanRules())
	case http.MethodPut:
		var req struct {
			Exclude []string `json:"exclude"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		rules, err := normalizeScanExcludeRules(req.Exclude)
		if err != nil {
			if err == errScanRuleTooMany {
				writeError(w, 400, "一次最多设置 200 条排除规则")
			} else {
				writeError(w, 400, "排除规则过长")
			}
			return
		}
		if err := a.store.saveGameScanExclude(rules); err != nil {
			writeError(w, 500, "保存扫描规则失败")
			return
		}
		writeJSON(w, 200, a.store.loadGameScanRules())
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (a *App) handleGameScanIgnores(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req struct {
			Path string `json:"path"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		p := strings.TrimSpace(req.Path)
		if p == "" || len(p) > 1024 {
			writeError(w, 400, "无效的忽略路径")
			return
		}
		ignored, err := a.store.addGameScanIgnored(p)
		if err != nil {
			writeError(w, 500, "保存扫描规则失败")
			return
		}
		writeJSON(w, 200, map[string]any{"ignored": ignored})
	case http.MethodDelete:
		p := strings.TrimSpace(r.URL.Query().Get("path"))
		if p == "" {
			var req struct {
				Path string `json:"path"`
			}
			if err := readJSON(r, &req); err != nil {
				writeError(w, 400, "请求格式错误")
				return
			}
			p = strings.TrimSpace(req.Path)
		}
		if p == "" {
			writeError(w, 400, "无效的忽略路径")
			return
		}
		ignored, err := a.store.removeGameScanIgnored(p)
		if err != nil {
			writeError(w, 500, "保存扫描规则失败")
			return
		}
		writeJSON(w, 200, map[string]any{"ignored": ignored})
	default:
		writeError(w, 405, "method not allowed")
	}
}
