package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const lastHealthCheckSettingKey = "last_health_check_at"

type healthWebhookGame struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Key       string `json:"key"`
	Message   string `json:"message"`
	CheckedAt int64  `json:"checked_at"`
}

type healthWebhookPayload struct {
	Event     string              `json:"event"`
	Checked   int                 `json:"checked"`
	Failed    int                 `json:"failed"`
	Timestamp int64               `json:"timestamp"`
	Games     []healthWebhookGame `json:"games"`
}

// RunScheduledHealthChecks runs the health checks when the configured interval
// has elapsed since the previous run, persists the timestamp and sends a
// webhook alert when unhealthy games are found.
func (a *App) RunScheduledHealthChecks(at time.Time) (checked, failed int, err error) {
	if a.cfg.HealthCheckHours <= 0 {
		return 0, 0, nil
	}
	if raw, err := a.store.GetAppSetting(lastHealthCheckSettingKey); err == nil && strings.TrimSpace(raw) != "" {
		if last, parseErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); parseErr == nil && last > 0 {
			if at.Unix()-last < int64(a.cfg.HealthCheckHours)*3600 {
				return 0, 0, nil
			}
		}
	}
	results, failedCount := a.runAllGameHealthChecks()
	if err := a.store.SetAppSetting(lastHealthCheckSettingKey, strconv.FormatInt(at.Unix(), 10)); err != nil {
		return len(results), failedCount, err
	}
	if failedCount > 0 && strings.TrimSpace(a.cfg.HealthWebhookURL) != "" {
		if hookErr := a.sendHealthWebhook(at, results, failedCount); hookErr != nil {
			return len(results), failedCount, fmt.Errorf("health webhook: %w", hookErr)
		}
	}
	return len(results), failedCount, nil
}

func (a *App) sendHealthWebhook(at time.Time, results map[int64]GameHealth, failed int) error {
	games, _ := a.store.ListGames(true)
	payload := healthWebhookPayload{
		Event: "game_health_alert", Checked: len(results), Failed: failed,
		Timestamp: at.Unix(), Games: []healthWebhookGame{},
	}
	for _, g := range games {
		h, ok := results[g.ID]
		if !ok || h.OK() {
			continue
		}
		payload.Games = append(payload.Games, healthWebhookGame{
			ID: g.ID, Name: g.Name, Key: g.Key, Message: h.Message, CheckedAt: h.CheckedAt,
		})
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.HealthWebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "rmo-health-check")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

// runHealthCheckMaintenance is the maintenance-loop wrapper for scheduled
// health checks.
func (a *App) runHealthCheckMaintenance() {
	a.maintenanceMu.Lock()
	defer a.maintenanceMu.Unlock()
	if a.cfg.HealthCheckHours <= 0 {
		return
	}
	checked, failed, err := a.RunScheduledHealthChecks(time.Now())
	if err != nil {
		log.Printf("scheduled game health check: %v", err)
	}
	if checked > 0 {
		log.Printf("scheduled game health check: checked %d game(s), %d failed", checked, failed)
	}
}

// GameHealth is the latest recorded storage health check for a game.
type GameHealth struct {
	GameID    int64  `json:"game_id"`
	Status    string `json:"status"` // ok | error
	Message   string `json:"message,omitempty"`
	CheckedAt int64  `json:"checked_at"`
}

func (h GameHealth) OK() bool { return h.Status == "ok" }

func (s *Store) UpsertGameHealth(h GameHealth) error {
	if h.CheckedAt == 0 {
		h.CheckedAt = now()
	}
	_, err := s.db.Exec(`INSERT INTO game_health (game_id,status,message,checked_at) VALUES (?,?,?,?)
		ON CONFLICT(game_id) DO UPDATE SET status=excluded.status, message=excluded.message, checked_at=excluded.checked_at`,
		h.GameID, h.Status, h.Message, h.CheckedAt)
	return err
}

func (s *Store) GetGameHealth(gameID int64) (GameHealth, bool, error) {
	var h GameHealth
	err := s.rdb().QueryRow(`SELECT game_id,status,message,checked_at FROM game_health WHERE game_id=?`, gameID).
		Scan(&h.GameID, &h.Status, &h.Message, &h.CheckedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return GameHealth{}, false, nil
	}
	if err != nil {
		return GameHealth{}, false, err
	}
	return h, true, nil
}

func (s *Store) ListGameHealth() (map[int64]GameHealth, error) {
	rows, err := s.rdb().Query(`SELECT game_id,status,message,checked_at FROM game_health`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]GameHealth{}
	for rows.Next() {
		var h GameHealth
		if err := rows.Scan(&h.GameID, &h.Status, &h.Message, &h.CheckedAt); err != nil {
			return nil, err
		}
		out[h.GameID] = h
	}
	return out, rows.Err()
}

// checkAndRecordGameHealth runs the storage check for g and persists the
// result so the admin game list and overview can surface failures.
func (a *App) checkAndRecordGameHealth(ctx context.Context, g Game) GameHealth {
	resp := a.checkGameStorage(ctx, g)
	h := GameHealth{GameID: g.ID, Status: "ok", CheckedAt: now()}
	if !resp.OK {
		h.Status = "error"
		h.Message = resp.Error
		if h.Message == "" {
			h.Message = "存储检查失败"
		}
	}
	_ = a.store.UpsertGameHealth(h)
	return h
}

func (a *App) handleAdminGameHealthCheck(w http.ResponseWriter, r *http.Request, admin User, id int64) {
	g, err := a.store.GetGame(id)
	if err != nil {
		writeError(w, 404, "游戏不存在")
		return
	}
	if r.Method == http.MethodGet {
		h, ok, err := a.store.GetGameHealth(id)
		if err != nil {
			writeError(w, 500, "读取健康检查结果失败")
			return
		}
		if !ok {
			writeJSON(w, 200, map[string]any{"health": nil})
			return
		}
		writeJSON(w, 200, map[string]any{"health": h})
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	h := a.checkAndRecordGameHealth(ctx, g)
	writeJSON(w, 200, map[string]any{"health": h})
}

// runAllGameHealthChecks checks every registered game (bounded concurrency)
// and returns the refreshed health map plus the failure count.
func (a *App) runAllGameHealthChecks() (map[int64]GameHealth, int) {
	return a.runAllGameHealthChecksContext(context.Background())
}

func (a *App) runAllGameHealthChecksContext(parent context.Context) (map[int64]GameHealth, int) {
	results := map[int64]GameHealth{}
	if parent.Err() != nil {
		return results, 0
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		return results, 0
	}
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, g := range games {
		if parent.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(g Game) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(parent, 10*time.Second)
			defer cancel()
			h := a.checkAndRecordGameHealth(ctx, g)
			mu.Lock()
			results[g.ID] = h
			mu.Unlock()
		}(g)
	}
	wg.Wait()
	failed := 0
	for _, h := range results {
		if !h.OK() {
			failed++
		}
	}
	return results, failed
}

// handleAdminGamesHealthCheck checks every registered game (bounded
// concurrency) and returns the refreshed health map.
func (a *App) handleAdminGamesHealthCheck(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	results, failed := a.runAllGameHealthChecks()
	writeJSON(w, 200, map[string]any{"health": results, "checked": len(results), "failed": failed})
}
