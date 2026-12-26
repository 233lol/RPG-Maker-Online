package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestAdminGameQueryFilterSortPaginate(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	// Register a second (MZ, disabled, restricted) game next to the fixture.
	mzDir := filepath.Join(filepath.Dir(env.gameDir), "AlphaMZGame")
	for rel, content := range map[string]string{
		"www/index.html":       "<!doctype html><html><body></body></html>",
		"www/js/rmmz_core.js":  "window.RPGMAKER_NAME='MZ';",
		"www/data/System.json": `{"gameTitle":"Alpha"}`,
	} {
		p := filepath.Join(mzDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := env.app.RegisterGame(mzDir); err != nil {
		t.Fatalf("register mz game: %v", err)
	}
	games, err := env.store.ListGames(true)
	if err != nil || len(games) != 2 {
		t.Fatalf("games=%d err=%v", len(games), err)
	}
	var zeta, alpha Game
	for _, g := range games {
		if g.Engine == "mz" {
			alpha = g
		} else {
			zeta = g
		}
	}
	if err := env.store.UpdateGameFields(zeta.ID, "Zeta Quest", "", "RPG, Action", true); err != nil {
		t.Fatal(err)
	}
	if err := env.store.UpdateGameFields(alpha.ID, "Alpha Puzzle", "", "Puzzle", false); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetGameAccess(alpha.ID, "restricted", nil, nil); err != nil {
		t.Fatal(err)
	}

	type queryResp struct {
		Games    []map[string]any `json:"games"`
		Total    int              `json:"total"`
		TotalAll int              `json:"total_all"`
		Page     int              `json:"page"`
		PageSize int              `json:"page_size"`
		Counts   map[string]int   `json:"counts"`
		Tags     []string         `json:"tags"`
	}
	query := func(raw string) queryResp {
		t.Helper()
		res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/query"+raw, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("query %s status=%d body=%s", raw, res.StatusCode, readBody(t, res))
		}
		var out queryResp
		mustJSON(t, res, &out)
		return out
	}
	nameOf := func(row map[string]any) string {
		s, _ := row["name"].(string)
		return s
	}

	all := query("?sort=name&order=asc")
	if all.Total != 2 || all.TotalAll != 2 || len(all.Games) != 2 {
		t.Fatalf("all = %+v", all)
	}
	if nameOf(all.Games[0]) != "Alpha Puzzle" || nameOf(all.Games[1]) != "Zeta Quest" {
		t.Fatalf("name order = %v, %v", nameOf(all.Games[0]), nameOf(all.Games[1]))
	}
	if all.Counts["all"] != 2 || all.Counts["public"] != 1 || all.Counts["restricted"] != 1 {
		t.Fatalf("counts = %+v", all.Counts)
	}
	if len(all.Tags) != 3 {
		t.Fatalf("tags = %v", all.Tags)
	}
	if _, ok := all.Games[0]["created_at"]; !ok {
		t.Fatalf("missing created_at in row: %+v", all.Games[0])
	}

	desc := query("?sort=name&order=desc")
	if nameOf(desc.Games[0]) != "Zeta Quest" {
		t.Fatalf("desc order first = %s", nameOf(desc.Games[0]))
	}

	search := query("?q=zeta")
	if search.Total != 1 || nameOf(search.Games[0]) != "Zeta Quest" {
		t.Fatalf("search = %+v", search)
	}
	searchTag := query("?q=action")
	if searchTag.Total != 1 || nameOf(searchTag.Games[0]) != "Zeta Quest" {
		t.Fatalf("tag search = %+v", searchTag)
	}

	if got := query("?engine=mz"); got.Total != 1 || nameOf(got.Games[0]) != "Alpha Puzzle" {
		t.Fatalf("engine filter = %+v", got)
	}
	if got := query("?engine=mv"); got.Total != 1 || nameOf(got.Games[0]) != "Zeta Quest" {
		t.Fatalf("engine mv filter = %+v", got)
	}
	if got := query("?status=disabled"); got.Total != 1 || nameOf(got.Games[0]) != "Alpha Puzzle" {
		t.Fatalf("status filter = %+v", got)
	}
	if got := query("?storage=local"); got.Total != 2 {
		t.Fatalf("storage filter = %+v", got)
	}
	if got := query("?storage=s3"); got.Total != 0 {
		t.Fatalf("storage s3 filter = %+v", got)
	}
	if got := query("?tag=action"); got.Total != 1 || nameOf(got.Games[0]) != "Zeta Quest" {
		t.Fatalf("tag filter = %+v", got)
	}
	restricted := query("?access=restricted")
	if restricted.Total != 1 || nameOf(restricted.Games[0]) != "Alpha Puzzle" {
		t.Fatalf("restricted filter = %+v", restricted)
	}
	if restricted.Counts["all"] != 2 {
		t.Fatalf("access counts should ignore access filter: %+v", restricted.Counts)
	}
	publicOnly := query("?access=public")
	if publicOnly.Total != 1 || nameOf(publicOnly.Games[0]) != "Zeta Quest" {
		t.Fatalf("public filter = %+v", publicOnly)
	}

	paged := query("?sort=name&order=asc&page_size=1&page=2")
	if paged.Total != 2 || len(paged.Games) != 1 || nameOf(paged.Games[0]) != "Zeta Quest" || paged.Page != 2 {
		t.Fatalf("paged = %+v", paged)
	}
	beyond := query("?sort=name&page_size=1&page=5")
	if beyond.Total != 2 || len(beyond.Games) != 0 {
		t.Fatalf("beyond = %+v", beyond)
	}

	// Invalid parameters fall back to defaults instead of failing.
	fallback := query("?access=bogus&engine=xx&storage=yy&status=zz&sort=nope&order=sideways&page=-3&page_size=1000")
	if fallback.Total != 2 || fallback.Page != 1 || fallback.PageSize != 100 || len(fallback.Games) != 2 {
		t.Fatalf("fallback = %+v", fallback)
	}

	// The query endpoint is read-only; other methods fall through to the game
	// detail route and are rejected.
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/query", nil, []*http.Cookie{env.cookie}, extraJSONHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("POST status=%d", res.StatusCode)
	}
	res.Body.Close()
}
