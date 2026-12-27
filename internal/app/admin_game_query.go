package app

import (
	"net/http"

	"rpgmaker-online/internal/gamequery"
)

// adminGameQueryResult is the paginated payload returned by
// GET /api/v1/admin/games/query.
type adminGameQueryResult struct {
	Games     []map[string]any `json:"games"`
	Total     int              `json:"total"`
	TotalAll  int              `json:"total_all"`
	Page      int              `json:"page"`
	PageSize  int              `json:"page_size"`
	Counts    map[string]int   `json:"counts"`
	Tags      []string         `json:"tags"`
	Sort      string           `json:"sort"`
	Order     string           `json:"order"`
	Query     string           `json:"query"`
	HasFilter bool             `json:"has_filter"`
}

// handleAdminGameQuery serves the admin game table with server-side search,
// filtering, sorting and pagination so large registries stay responsive.
func (a *App) handleAdminGameQuery(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	p := gamequery.Parse(r.URL.Query())
	page, total, counts, totalAll, err := a.store.QueryAdminGameCards(admin.ID, p)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	tagsByGame, _ := a.store.ListAllGameTags()
	allTags, _ := a.store.AdminGameTagOptions()
	if allTags == nil {
		allTags = []string{}
	}
	healthByGame, _ := a.store.ListGameHealth()
	out := make([]map[string]any, 0, len(page))
	for _, card := range page {
		item := gameCardItem(card, tagsByGame[card.ID])
		if h, ok := healthByGame[card.ID]; ok {
			item["health"] = h
		} else {
			item["health"] = nil
		}
		out = append(out, item)
	}
	writeJSON(w, 200, adminGameQueryResult{
		Games:     out,
		Total:     total,
		TotalAll:  totalAll,
		Page:      p.Page,
		PageSize:  p.PageSize,
		Counts:    counts,
		Tags:      allTags,
		Sort:      p.Sort,
		Order:     p.Order,
		Query:     p.Q,
		HasFilter: p.HasFilter(),
	})
}
