package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// RuntimeConfig holds per-game compatibility switches configured by admins.
type RuntimeConfig struct {
	DisableCheat bool `json:"disable_cheat"`
}

func parseRuntimeConfig(raw string) RuntimeConfig {
	var cfg RuntimeConfig
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	return cfg
}

func (a *App) gameCheatDisabled(g Game) bool {
	return parseRuntimeConfig(g.RuntimeConfig).DisableCheat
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
		mod := msg[idx+len(prefix):]
		mod = strings.TrimPrefix(strings.TrimSpace(mod), "`")
		mod = strings.TrimSuffix(strings.TrimSpace(mod), "`")
		if end := strings.Index(mod, suffix); end >= 0 {
			mod = strings.TrimSpace(mod[:end])
		}
		if mod == "" {
			mod = strings.TrimSpace(msg[idx+len(prefix):])
		}
		if len(mod) > 120 {
			mod = mod[:120]
		}
		out = append(out, CompatMissingModule{Module: mod, Count: count, LastAt: last})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out, nil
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
		writeJSON(w, 200, map[string]any{
			"missing_modules":    modules,
			"runtime_config":     parseRuntimeConfig(g.RuntimeConfig),
			"has_embedded_cheat": a.embeddedCheatEnabled(),
		})
	case http.MethodPatch:
		var req struct {
			DisableCheat *bool `json:"disable_cheat"`
		}
		if err := readJSON(r, &req); err != nil {
			writeError(w, 400, "请求格式错误")
			return
		}
		cfg := parseRuntimeConfig(g.RuntimeConfig)
		if req.DisableCheat != nil {
			cfg.DisableCheat = *req.DisableCheat
		}
		b, _ := json.Marshal(cfg)
		if err := a.store.UpdateGameRuntimeConfig(id, string(b)); err != nil {
			writeError(w, 500, "保存运行配置失败")
			return
		}
		a.audit(r, &admin, "", "game_runtime_config", fmt.Sprintf("%s：禁用内置作弊 UI=%t", g.Name, cfg.DisableCheat))
		writeJSON(w, 200, map[string]any{"runtime_config": cfg})
	default:
		writeError(w, 405, "method not allowed")
	}
}
