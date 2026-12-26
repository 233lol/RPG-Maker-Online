package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"time"
)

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

// handleAdminGamesHealthCheck checks every registered game (bounded
// concurrency) and returns the refreshed health map.
func (a *App) handleAdminGamesHealthCheck(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	games, err := a.store.ListGames(true)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	const workers = 4
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	results := make(map[int64]GameHealth, len(games))
	for _, g := range games {
		wg.Add(1)
		sem <- struct{}{}
		go func(g Game) {
			defer wg.Done()
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
	writeJSON(w, 200, map[string]any{"health": results, "checked": len(results), "failed": failed})
}
