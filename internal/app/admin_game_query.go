package app

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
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

type adminGameQueryParams struct {
	Q        string
	Access   string
	Engine   string
	Storage  string
	Status   string
	Health   string
	Tag      string
	Sort     string
	Order    string
	Page     int
	PageSize int
}

func parseAdminGameQuery(r *http.Request) adminGameQueryParams {
	qv := r.URL.Query()
	p := adminGameQueryParams{
		Q:       strings.TrimSpace(qv.Get("q")),
		Access:  strings.ToLower(strings.TrimSpace(qv.Get("access"))),
		Engine:  strings.ToLower(strings.TrimSpace(qv.Get("engine"))),
		Storage: strings.ToLower(strings.TrimSpace(qv.Get("storage"))),
		Status:  strings.ToLower(strings.TrimSpace(qv.Get("status"))),
		Health:  strings.ToLower(strings.TrimSpace(qv.Get("health"))),
		Tag:     strings.TrimSpace(qv.Get("tag")),
		Sort:    strings.ToLower(strings.TrimSpace(qv.Get("sort"))),
		Order:   strings.ToLower(strings.TrimSpace(qv.Get("order"))),
	}
	switch p.Access {
	case "public", "restricted":
	default:
		p.Access = "all"
	}
	switch p.Engine {
	case "mv", "mz":
	default:
		p.Engine = "all"
	}
	switch p.Storage {
	case "local", "smb", "s3", "pack", "tar", "zip", "7z", "archive":
	default:
		p.Storage = "all"
	}
	switch p.Status {
	case "enabled", "disabled":
	default:
		p.Status = "all"
	}
	switch p.Health {
	case "ok", "error", "unchecked":
	default:
		p.Health = "all"
	}
	switch p.Sort {
	case "created", "updated", "playtime", "saves", "rating":
	default:
		p.Sort = "name"
	}
	if p.Order != "asc" && p.Order != "desc" {
		p.Order = "asc"
		if p.Sort != "name" {
			p.Order = "desc"
		}
	}
	p.Page = 1
	if n, err := strconv.Atoi(qv.Get("page")); err == nil && n > 0 {
		p.Page = n
	}
	p.PageSize = 20
	if n, err := strconv.Atoi(qv.Get("page_size")); err == nil && n > 0 {
		p.PageSize = n
	}
	if p.PageSize > 100 {
		p.PageSize = 100
	}
	return p
}

func adminGameStorageBucket(card GameListEntry) string {
	kind := normalizeStorageKind(card.StorageKind)
	if kind == storageKindLocal() && isSMBLocalPath(card.RootPath) {
		return "smb"
	}
	return kind
}

func adminGameMatchesQuery(card GameListEntry, p adminGameQueryParams) bool {
	g := card.Game
	if p.Engine != "all" && strings.ToLower(g.Engine) != p.Engine {
		return false
	}
	if p.Storage != "all" {
		bucket := adminGameStorageBucket(card)
		if p.Storage == "archive" {
			if !isArchiveStorageKind(bucket) {
				return false
			}
		} else if bucket != p.Storage {
			return false
		}
	}
	if p.Status == "enabled" && !g.Enabled {
		return false
	}
	if p.Status == "disabled" && g.Enabled {
		return false
	}
	if p.Tag != "" {
		found := false
		for _, tag := range splitGameTags(g.Tags) {
			if strings.EqualFold(tag, p.Tag) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if p.Q != "" {
		needle := strings.ToLower(p.Q)
		haystack := strings.ToLower(strings.Join([]string{
			g.Name, g.Title, g.Key, g.Tags, g.Developer, g.Publisher, g.Version,
		}, "\n"))
		if !strings.Contains(haystack, needle) {
			return false
		}
	}
	return true
}

// handleAdminGameQuery serves the admin game table with server-side search,
// filtering, sorting and pagination so large registries stay responsive.
func (a *App) handleAdminGameQuery(w http.ResponseWriter, r *http.Request, admin User) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	p := parseAdminGameQuery(r)
	cards, err := a.store.ListGameCards(admin.ID, true)
	if err != nil {
		writeError(w, 500, "读取游戏列表失败")
		return
	}
	tagsByGame, _ := a.store.ListAllGameTags()

	tagSet := map[string]string{}
	for _, card := range cards {
		for _, tag := range splitGameTags(card.Tags) {
			key := strings.ToLower(tag)
			if _, ok := tagSet[key]; !ok {
				tagSet[key] = tag
			}
		}
	}
	allTags := make([]string, 0, len(tagSet))
	for _, tag := range tagSet {
		allTags = append(allTags, tag)
	}
	sort.Slice(allTags, func(i, j int) bool { return strings.ToLower(allTags[i]) < strings.ToLower(allTags[j]) })

	healthByGame, _ := a.store.ListGameHealth()
	matched := make([]GameListEntry, 0, len(cards))
	counts := map[string]int{"all": 0, "public": 0, "restricted": 0}
	for _, card := range cards {
		if p.Health != "all" {
			h, ok := healthByGame[card.ID]
			switch p.Health {
			case "ok":
				if !ok || h.Status != "ok" {
					continue
				}
			case "error":
				if !ok || h.Status == "ok" {
					continue
				}
			case "unchecked":
				if ok {
					continue
				}
			}
		}
		if adminGameMatchesQuery(card, p) {
			matched = append(matched, card)
			counts["all"]++
			if card.AccessMode == gameAccessRestricted {
				counts["restricted"]++
			} else {
				counts["public"]++
			}
		}
	}

	visible := make([]GameListEntry, 0, len(matched))
	for _, card := range matched {
		if p.Access == "restricted" && card.AccessMode != gameAccessRestricted {
			continue
		}
		if p.Access == "public" && card.AccessMode == gameAccessRestricted {
			continue
		}
		visible = append(visible, card)
	}

	sort.SliceStable(visible, func(i, j int) bool {
		a, b := visible[i], visible[j]
		var cmp int
		switch p.Sort {
		case "created":
			cmp = compareInt64(a.CreatedAt, b.CreatedAt)
		case "updated":
			cmp = compareInt64(a.UpdatedAt, b.UpdatedAt)
		case "playtime":
			cmp = compareInt64(a.PlaytimeSeconds, b.PlaytimeSeconds)
		case "saves":
			if c := compareInt64(a.SaveBytes, b.SaveBytes); c != 0 {
				cmp = c
			} else {
				cmp = compareInt64(a.SaveCount, b.SaveCount)
			}
		case "rating":
			if a.RatingAvg != b.RatingAvg {
				if a.RatingAvg < b.RatingAvg {
					cmp = -1
				} else {
					cmp = 1
				}
			} else {
				cmp = compareInt64(int64(a.RatingCount), int64(b.RatingCount))
			}
		default:
			cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			if cmp == 0 {
				cmp = compareInt64(a.ID, b.ID)
			}
		}
		if p.Order == "desc" {
			return cmp > 0
		}
		return cmp < 0
	})

	total := len(visible)
	start := (p.Page - 1) * p.PageSize
	if start > total {
		start = total
	}
	end := start + p.PageSize
	if end > total {
		end = total
	}
	page := visible[start:end]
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
		TotalAll:  len(cards),
		Page:      p.Page,
		PageSize:  p.PageSize,
		Counts:    counts,
		Tags:      allTags,
		Sort:      p.Sort,
		Order:     p.Order,
		Query:     p.Q,
		HasFilter: p.Q != "" || p.Engine != "all" || p.Storage != "all" || p.Status != "all" || p.Tag != "" || p.Health != "all",
	})
}

func compareInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}
