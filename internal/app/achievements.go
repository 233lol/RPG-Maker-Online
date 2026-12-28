package app

import "net/http"

// AchievementDef is one catalog entry for the personal achievements shown on
// the stats and profile pages. Titles/descriptions are localized in the UI by
// achievement id.
type AchievementDef struct {
	ID     string
	Target int64
	Unit   string // "games" | "count" | "seconds" | "days"
}

var achievementDefs = []AchievementDef{
	{ID: "first_play", Target: 1, Unit: "games"},
	{ID: "play_1h", Target: 3600, Unit: "seconds"},
	{ID: "play_10h", Target: 36000, Unit: "seconds"},
	{ID: "play_100h", Target: 360000, Unit: "seconds"},
	{ID: "complete_1", Target: 1, Unit: "games"},
	{ID: "complete_5", Target: 5, Unit: "games"},
	{ID: "favorite_5", Target: 5, Unit: "games"},
	{ID: "review_3", Target: 3, Unit: "count"},
	{ID: "snapshot_10", Target: 10, Unit: "count"},
	{ID: "active_7d", Target: 7, Unit: "days"},
	{ID: "variety_5", Target: 5, Unit: "games"},
}

// AchievementProgress is the evaluation result for one achievement.
type AchievementProgress struct {
	ID         string `json:"id"`
	Progress   int64  `json:"progress"`
	Target     int64  `json:"target"`
	Unit       string `json:"unit"`
	Unlocked   bool   `json:"unlocked"`
	UnlockedAt int64  `json:"unlocked_at,omitempty"`
}

type achievementMetrics struct {
	played       int64
	completed    int64
	favorites    int64
	reviews      int64
	snapshots    int64
	activeDays   int64
	totalSeconds int64
}

func (s *Store) achievementMetricsFor(userID int64) (achievementMetrics, error) {
	var m achievementMetrics
	if err := s.rdb().QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN play_count>0 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='completed' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN favorite=1 THEN 1 ELSE 0 END),0),
		COALESCE(SUM(playtime_seconds),0)
		FROM user_games WHERE user_id=?`, userID).Scan(&m.played, &m.completed, &m.favorites, &m.totalSeconds); err != nil {
		return m, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM game_reviews WHERE user_id=?`, userID).Scan(&m.reviews); err != nil {
		return m, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(*) FROM save_snapshots WHERE user_id=?`, userID).Scan(&m.snapshots); err != nil {
		return m, err
	}
	if err := s.rdb().QueryRow(`SELECT COUNT(DISTINCT day) FROM playtime_daily WHERE user_id=?`, userID).Scan(&m.activeDays); err != nil {
		return m, err
	}
	return m, nil
}

func (m achievementMetrics) progressFor(id string) int64 {
	switch id {
	case "first_play":
		return m.played
	case "play_1h", "play_10h", "play_100h":
		return m.totalSeconds
	case "complete_1", "complete_5":
		return m.completed
	case "favorite_5":
		return m.favorites
	case "review_3":
		return m.reviews
	case "snapshot_10":
		return m.snapshots
	case "active_7d":
		return m.activeDays
	case "variety_5":
		return m.played
	}
	return 0
}

// EvaluateAchievements computes the user's achievement progress and persists
// the unlock time for newly reached achievements.
func (s *Store) EvaluateAchievements(userID int64) ([]AchievementProgress, error) {
	m, err := s.achievementMetricsFor(userID)
	if err != nil {
		return nil, err
	}
	unlockedAt := map[string]int64{}
	rows, err := s.rdb().Query(`SELECT achievement_id,unlocked_at FROM user_achievements WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var ts int64
		if err := rows.Scan(&id, &ts); err != nil {
			rows.Close()
			return nil, err
		}
		unlockedAt[id] = ts
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]AchievementProgress, 0, len(achievementDefs))
	ts := now()
	for _, def := range achievementDefs {
		progress := m.progressFor(def.ID)
		p := AchievementProgress{ID: def.ID, Progress: progress, Target: def.Target, Unit: def.Unit}
		if progress >= def.Target {
			p.Unlocked = true
			if at, ok := unlockedAt[def.ID]; ok {
				p.UnlockedAt = at
			} else {
				p.UnlockedAt = ts
				if _, err := s.db.Exec(`INSERT INTO user_achievements(user_id,achievement_id,unlocked_at) VALUES(?,?,?)
					ON CONFLICT(user_id,achievement_id) DO NOTHING`, userID, def.ID, ts); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (a *App) handleMeAchievements(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	list, err := a.store.EvaluateAchievements(u.ID)
	if err != nil {
		writeError(w, 500, "读取成就失败")
		return
	}
	unlocked := 0
	for _, p := range list {
		if p.Unlocked {
			unlocked++
		}
	}
	writeJSON(w, 200, map[string]any{"achievements": list, "unlocked": unlocked, "total": len(list)})
}

func (a *App) handleGameProgress(w http.ResponseWriter, r *http.Request, id int64) {
	u, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !a.mutationAllowed(w, r) {
		return
	}
	if _, ok := a.gameAccess(w, r, u, id); !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, 400, "请求格式错误")
		return
	}
	if !validGameStatuses[req.Status] {
		writeError(w, 400, "无效的通关状态")
		return
	}
	st, err := a.store.SetUserGameStatus(u.ID, id, req.Status)
	if err != nil {
		writeError(w, 500, "保存通关状态失败")
		return
	}
	resp := map[string]any{"status": st.Status, "status_updated_at": st.StatusUpdatedAt}
	if st.Status == "completed" && st.StatusUpdatedAt > 0 {
		resp["completed_at"] = st.StatusUpdatedAt
	}
	writeJSON(w, 200, resp)
}

// achievementSummaryForProfile returns evaluated achievements without creating
// a second API shape.
func (a *App) achievementsForUser(userID int64) ([]AchievementProgress, error) {
	return a.store.EvaluateAchievements(userID)
}
