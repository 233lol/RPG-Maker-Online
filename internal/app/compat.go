package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// RuntimeConfig holds per-game compatibility switches configured by admins.
type RuntimeConfig struct {
	DisableCheat      bool           `json:"disable_cheat"`
	DisableSaves      bool           `json:"disable_saves,omitempty"`
	MaxSaveMB         int64          `json:"max_save_mb,omitempty"`
	SaveQuotaMB       int64          `json:"save_quota_mb,omitempty"`
	HistoryKeep       int            `json:"history_keep,omitempty"`
	SnapshotLimit     int            `json:"snapshot_limit,omitempty"`
	ContentCheckFiles []string       `json:"content_check_files,omitempty"`
	AvailableFrom     int64          `json:"available_from,omitempty"`
	AvailableUntil    int64          `json:"available_until,omitempty"`
	DefaultPrefs      map[string]any `json:"default_prefs,omitempty"`
}

// normalizeGameDefaultPrefs validates admin-configured per-game default
// runtime preferences (the subset of client preferences that is safe to set
// server-side). Returns nil/false on invalid keys or values.
func normalizeGameDefaultPrefs(input map[string]any) (map[string]any, bool) {
	if len(input) == 0 {
		return nil, true
	}
	out := map[string]any{}
	for k, v := range input {
		switch k {
		case "touch":
			s, ok := v.(string)
			if !ok || (s != "auto" && s != "on" && s != "off") {
				return nil, false
			}
			out[k] = s
		case "layout":
			s, ok := v.(string)
			if !ok || (s != "default" && s != "left") {
				return nil, false
			}
			out[k] = s
		case "touchScale":
			s, ok := v.(string)
			if !ok || (s != "small" && s != "medium" && s != "large") {
				return nil, false
			}
			out[k] = s
		case "touchOpacity":
			s, ok := v.(string)
			if !ok || (s != "low" && s != "normal" && s != "high") {
				return nil, false
			}
			out[k] = s
		case "hideStatus", "hideGear", "showDebugKeys", "gamepad", "gamepadVibration", "autoFullscreen":
			b, ok := v.(bool)
			if !ok {
				return nil, false
			}
			out[k] = b
		case "gamepadDeadzone":
			s, ok := v.(string)
			if !ok || (s != "low" && s != "medium" && s != "high") {
				return nil, false
			}
			out[k] = s
		default:
			return nil, false
		}
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > 4096 {
		return nil, false
	}
	return out, true
}

// gameAvailabilityText renders the configured availability window with exact
// timestamps for closed pages and runtime messages.
func gameAvailabilityText(g Game, nowUnix int64) string {
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	format := func(ts int64) string { return time.Unix(ts, 0).Format("2006-01-02 15:04 MST") }
	switch {
	case cfg.AvailableFrom > 0 && cfg.AvailableUntil > 0:
		state := ""
		if nowUnix > 0 && nowUnix < cfg.AvailableFrom {
			state = "（尚未开放）"
		} else if nowUnix > 0 && nowUnix > cfg.AvailableUntil {
			state = "（已结束）"
		}
		return fmt.Sprintf("开放时间：%s 至 %s%s", format(cfg.AvailableFrom), format(cfg.AvailableUntil), state)
	case cfg.AvailableFrom > 0:
		return fmt.Sprintf("开放时间：%s 起", format(cfg.AvailableFrom))
	case cfg.AvailableUntil > 0:
		return fmt.Sprintf("开放时间：截至 %s", format(cfg.AvailableUntil))
	default:
		return "未设置开放时间限制"
	}
}

// gameAvailableNow reports whether g is inside its optional access window.
func gameAvailableNow(g Game, nowUnix int64) bool {
	cfg := parseRuntimeConfig(g.RuntimeConfig)
	if cfg.AvailableFrom > 0 && nowUnix < cfg.AvailableFrom {
		return false
	}
	if cfg.AvailableUntil > 0 && nowUnix > cfg.AvailableUntil {
		return false
	}
	return true
}

func parseRuntimeConfig(raw string) RuntimeConfig {
	var cfg RuntimeConfig
	if raw == "" {
		return cfg
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return cfg
	}
	_ = json.Unmarshal([]byte(trimmed), &cfg)
	return cfg
}

func (a *App) gameCheatDisabled(g Game) bool {
	return parseRuntimeConfig(g.RuntimeConfig).DisableCheat
}

func (a *App) gameSavesDisabled(g Game) bool {
	return parseRuntimeConfig(g.RuntimeConfig).DisableSaves
}

// rejectDisabledSaves writes a 403 response when the game's save policy
// disables save mutations. It returns true when the request was rejected.
func (a *App) rejectDisabledSaves(w http.ResponseWriter, g Game) bool {
	if !a.gameSavesDisabled(g) {
		return false
	}
	writeError(w, 403, "该游戏已禁用存档")
	return true
}

// gameHistoryKeep returns how many save revisions to keep for g, honoring the
// per-game history_keep override when set.
func (a *App) gameHistoryKeep(g Game) int {
	keep := a.cfg.HistoryKeep
	if v := parseRuntimeConfig(g.RuntimeConfig).HistoryKeep; v > 0 {
		keep = v
	}
	return keep
}

const maxRuntimeConfigMB int64 = 1 << 20

func runtimeConfigMBBytes(mb int64) int64 {
	if mb <= 0 {
		return 0
	}
	if mb > maxRuntimeConfigMB {
		mb = maxRuntimeConfigMB
	}
	return mb << 20
}

func validRuntimeConfigMB(v int64) bool {
	return v >= 0 && v <= maxRuntimeConfigMB
}

// gameSnapshotLimit returns the effective manual snapshot limit for g,
// honoring the per-game override when set.
func (a *App) gameSnapshotLimit(g Game) int {
	if v := parseRuntimeConfig(g.RuntimeConfig).SnapshotLimit; v > 0 {
		return v
	}
	return a.cfg.SnapshotLimit
}

// gameMaxSaveBytes returns the effective per-save-file limit for g: the
// global limit, optionally lowered by the game's max_save_mb override.
func (a *App) gameMaxSaveBytes(g Game) int64 {
	limit := a.cfg.MaxSaveBytes
	if mb := parseRuntimeConfig(g.RuntimeConfig).MaxSaveMB; mb > 0 {
		if override := runtimeConfigMBBytes(mb); override < limit {
			limit = override
		}
	}
	return limit
}

type CompatMissingModule struct {
	Module string `json:"module"`
	Count  int    `json:"count"`
	LastAt int64  `json:"last_at"`
}

// CompatSummary aggregates "unsupported Node module" runtime diagnostics for a
// game so admins can see which shims plugins are missing most often.
func (s *Store) CompatSummary(gameID int64) ([]CompatMissingModule, error) {
	rows, err := s.rdb().Query(`SELECT message, COUNT(*), MAX(created_at) FROM game_events
		WHERE game_id=? AND message LIKE '%不支持的 Node 模块：%'
		GROUP BY message ORDER BY COUNT(*) DESC, MAX(created_at) DESC LIMIT 100`, gameID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	const prefix = "不支持的 Node 模块："
	const suffix = "（已使用空实现兜底）"
	out := []CompatMissingModule{}
	for rows.Next() {
		var msg string
		var count int
		var last int64
		if err := rows.Scan(&msg, &count, &last); err != nil {
			return nil, err
		}
		idx := strings.Index(msg, prefix)
		if idx < 0 {
			continue
		}
		mod := strings.TrimPrefix(strings.TrimSpace(msg[idx+len(prefix):]), "`")
		if end := strings.Index(mod, suffix); end >= 0 {
			mod = strings.TrimSpace(mod[:end])
		}
		if end := strings.Index(mod, "（"); end >= 0 {
			mod = strings.TrimSpace(mod[:end])
		}
		if end := strings.Index(mod, "("); end >= 0 {
			mod = strings.TrimSpace(mod[:end])
		}
		mod = strings.Trim(mod, "` ")
		if mod == "" {
			mod = strings.TrimSpace(msg[idx+len(prefix):])
		}
		mod = truncateUTF8(mod, 120)
		out = append(out, CompatMissingModule{Module: mod, Count: count, LastAt: last})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out, nil
}

// CompatProfile is a per-game compatibility summary derived from runtime
// diagnostics and the static plugin scan.
type CompatProfile struct {
	Level              string   `json:"level"` // full | partial | limited
	MissingModules     []string `json:"missing_modules"`
	UnsupportedModules []string `json:"unsupported_modules"`
	PartialModules     []string `json:"partial_modules"`
	ExternalModules    []string `json:"external_modules"`
	Recommendations    []string `json:"recommendations"`
}

func buildCompatProfile(missing []CompatMissingModule, requires []StaticRequire) CompatProfile {
	profile := CompatProfile{
		Level:              "full",
		MissingModules:     []string{},
		UnsupportedModules: []string{},
		PartialModules:     []string{},
		ExternalModules:    []string{},
		Recommendations:    []string{},
	}
	seenMissing := map[string]bool{}
	for _, m := range missing {
		if m.Module != "" && !seenMissing[m.Module] {
			seenMissing[m.Module] = true
			profile.MissingModules = append(profile.MissingModules, m.Module)
		}
	}
	for _, req := range requires {
		switch req.Support {
		case "unsupported":
			profile.UnsupportedModules = append(profile.UnsupportedModules, req.Module)
		case "partial":
			profile.PartialModules = append(profile.PartialModules, req.Module)
		case "unknown":
			profile.ExternalModules = append(profile.ExternalModules, req.Module)
		}
	}
	switch {
	case len(profile.MissingModules) > 0 || len(profile.UnsupportedModules) > 0:
		profile.Level = "limited"
	case len(profile.PartialModules) > 0 || len(profile.ExternalModules) > 0:
		profile.Level = "partial"
	}
	if len(profile.MissingModules) > 0 {
		profile.Recommendations = append(profile.Recommendations, "runtime_missing_modules")
	}
	if len(profile.UnsupportedModules) > 0 || len(profile.PartialModules) > 0 {
		profile.Recommendations = append(profile.Recommendations, "partial_shims")
	}
	for _, mod := range profile.PartialModules {
		if mod == "worker_threads" {
			profile.Recommendations = append(profile.Recommendations, "worker_threads_fallback")
			break
		}
	}
	if len(profile.ExternalModules) > 0 {
		profile.Recommendations = append(profile.Recommendations, "external_modules")
	}
	return profile
}

func (a *App) handleAdminGameCompat(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		modules, err := a.store.CompatSummary(id)
		if err != nil {
			writeError(w, 500, "读取兼容性诊断失败")
			return
		}
		staticRequires, _ := a.ScanStaticNodeRequires(g)
		writeJSON(w, 200, map[string]any{
			"missing_modules":    modules,
			"static_requires":    staticRequires,
			"profile":            buildCompatProfile(modules, staticRequires),
			"runtime_config":     parseRuntimeConfig(g.RuntimeConfig),
			"has_embedded_cheat": a.embeddedCheatEnabled(),
		})
	case http.MethodPatch:
		var req struct {
			DisableCheat      *bool           `json:"disable_cheat"`
			DisableSaves      *bool           `json:"disable_saves"`
			MaxSaveMB         *int64          `json:"max_save_mb"`
			SaveQuotaMB       *int64          `json:"save_quota_mb"`
			HistoryKeep       *int            `json:"history_keep"`
			SnapshotLimit     *int            `json:"snapshot_limit"`
			ContentCheckFiles *[]string       `json:"content_check_files"`
			AvailableFrom     *int64          `json:"available_from"`
			AvailableUntil    *int64          `json:"available_until"`
			DefaultPrefs      *map[string]any `json:"default_prefs"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		cfg := parseRuntimeConfig(g.RuntimeConfig)
		if req.DisableCheat != nil {
			cfg.DisableCheat = *req.DisableCheat
		}
		if req.DisableSaves != nil {
			cfg.DisableSaves = *req.DisableSaves
		}
		if req.MaxSaveMB != nil {
			if !validRuntimeConfigMB(*req.MaxSaveMB) {
				writeError(w, 400, "无效的存档上限")
				return
			}
			cfg.MaxSaveMB = *req.MaxSaveMB
		}
		if req.SaveQuotaMB != nil {
			if !validRuntimeConfigMB(*req.SaveQuotaMB) {
				writeError(w, 400, "无效的存档配额")
				return
			}
			cfg.SaveQuotaMB = *req.SaveQuotaMB
		}
		if req.HistoryKeep != nil {
			if *req.HistoryKeep < 0 || *req.HistoryKeep > 1000 {
				writeError(w, 400, "无效的历史版本保留数")
				return
			}
			cfg.HistoryKeep = *req.HistoryKeep
		}
		if req.SnapshotLimit != nil {
			if *req.SnapshotLimit < 0 || *req.SnapshotLimit > 1000 {
				writeError(w, 400, "无效的快照上限")
				return
			}
			cfg.SnapshotLimit = *req.SnapshotLimit
		}
		if req.ContentCheckFiles != nil {
			files, ok := normalizeGameContentCheckFiles(*req.ContentCheckFiles)
			if !ok {
				writeError(w, 400, "无效的内容检查文件")
				return
			}
			cfg.ContentCheckFiles = files
		}
		if req.AvailableFrom != nil {
			cfg.AvailableFrom = *req.AvailableFrom
		}
		if req.AvailableUntil != nil {
			cfg.AvailableUntil = *req.AvailableUntil
		}
		if req.DefaultPrefs != nil {
			prefs, ok := normalizeGameDefaultPrefs(*req.DefaultPrefs)
			if !ok {
				writeError(w, 400, "无效的默认运行偏好")
				return
			}
			cfg.DefaultPrefs = prefs
		}
		if cfg.AvailableFrom < 0 || cfg.AvailableUntil < 0 || (cfg.AvailableFrom > 0 && cfg.AvailableUntil > 0 && cfg.AvailableUntil <= cfg.AvailableFrom) {
			writeError(w, 400, "无效的开放时间范围")
			return
		}
		b, _ := json.Marshal(cfg)
		if err := a.store.UpdateGameRuntimeConfig(id, string(b)); err != nil {
			writeError(w, 500, "保存运行配置失败")
			return
		}
		a.audit(r, &admin, "", "game_runtime_config", fmt.Sprintf("%s：禁用内置作弊 UI=%t，禁用存档=%t，单文件存档上限=%d MB，每用户存档配额=%d MB，历史版本保留=%d", g.Name, cfg.DisableCheat, cfg.DisableSaves, cfg.MaxSaveMB, cfg.SaveQuotaMB, cfg.HistoryKeep))
		writeJSON(w, 200, map[string]any{"runtime_config": cfg})
	default:
		writeError(w, 405, "method not allowed")
	}
}
