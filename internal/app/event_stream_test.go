package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestAdminEventStreamMergesAndPaginates(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	uid := int64(1)

	// Seed audit and runtime events with distinct timestamps.
	for i := 0; i < 3; i++ {
		env.app.audit(nil, &User{ID: uid, Username: "admin"}, "admin", "login", fmt.Sprintf("audit-%d", i))
		env.store.AddEvent(env.game.ID, &uid, "error", fmt.Sprintf("runtime-%d", i))
		env.store.AddEvent(env.game.ID, &uid, "info", fmt.Sprintf("runtime-info-%d", i))
	}
	// Unfiltered stream merges both sources and paginates by cursor.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/events/stream?limit=4", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("stream status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var page struct {
		Events  []AdminStreamEvent `json:"events"`
		HasMore bool               `json:"has_more"`
		Next    *EventStreamCursor `json:"next"`
	}
	if err := json.NewDecoder(res.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(page.Events) != 4 || !page.HasMore || page.Next == nil {
		t.Fatalf("unexpected first page: %+v", page)
	}
	sources := map[string]int{}
	for _, e := range page.Events {
		sources[e.Source]++
	}

	// Fetch the rest using the cursor; ensure no duplicates and all events present.
	seen := map[string]bool{}
	for _, e := range page.Events {
		seen[fmt.Sprintf("%s:%d", e.Source, e.ID)] = true
	}
	cursor := page.Next
	total := len(page.Events)
	for cursor != nil {
		url := fmt.Sprintf("/api/v1/admin/events/stream?limit=4&before_at=%d&before_source=%s&before_id=%d", cursor.CreatedAt, cursor.Source, cursor.ID)
		res = env.request(http.MethodGet, "localhost", url, nil, []*http.Cookie{env.cookie}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("page status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var p struct {
			Events  []AdminStreamEvent `json:"events"`
			HasMore bool               `json:"has_more"`
			Next    *EventStreamCursor `json:"next"`
		}
		if err := json.NewDecoder(res.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		for _, e := range p.Events {
			key := fmt.Sprintf("%s:%d", e.Source, e.ID)
			if seen[key] {
				t.Fatalf("duplicate event across pages: %s", key)
			}
			seen[key] = true
		}
		total += len(p.Events)
		if !p.HasMore {
			cursor = nil
		} else {
			cursor = p.Next
		}
	}
	if total < 9 {
		t.Fatalf("expected at least 9 events across pages, got %d", total)
	}
	// Recompute source counts across all pages by querying unfiltered with a big limit.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/events/stream?limit=200", nil, []*http.Cookie{env.cookie}, nil)
	var all struct {
		Events []AdminStreamEvent `json:"events"`
	}
	_ = json.NewDecoder(res.Body).Decode(&all)
	res.Body.Close()
	sources = map[string]int{}
	for _, e := range all.Events {
		sources[e.Source]++
	}
	if sources["audit"] == 0 || sources["runtime"] == 0 {
		t.Fatalf("expected mixed sources, got %v", sources)
	}

	// Source and game filters.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/events/stream?source=runtime&game_id="+jsonNumber(env.game.ID), nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("runtime filter status=%d", res.StatusCode)
	}
	var filtered struct {
		Events []AdminStreamEvent `json:"events"`
	}
	_ = json.NewDecoder(res.Body).Decode(&filtered)
	res.Body.Close()
	if len(filtered.Events) != 6 {
		t.Fatalf("runtime filtered events = %d, want 6", len(filtered.Events))
	}
	for _, e := range filtered.Events {
		if e.Source != "runtime" || e.GameID != env.game.ID || e.GameName == "" {
			t.Fatalf("unexpected filtered event: %+v", e)
		}
	}

	// Keyword search matches message text.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/events/stream?q=runtime-info", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("search status=%d", res.StatusCode)
	}
	var searched struct {
		Events []AdminStreamEvent `json:"events"`
	}
	_ = json.NewDecoder(res.Body).Decode(&searched)
	res.Body.Close()
	if len(searched.Events) != 3 {
		t.Fatalf("search events = %d, want 3", len(searched.Events))
	}
	for _, e := range searched.Events {
		if e.Source != "runtime" {
			t.Fatalf("expected runtime match, got %+v", e)
		}
	}

	// Requires admin role.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/events/stream", nil, nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("unauthenticated stream status=%d", res.StatusCode)
	}
	res.Body.Close()
}
