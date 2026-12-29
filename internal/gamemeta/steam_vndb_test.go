package gamemeta

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSourceRecognizesSteamAndVNDB(t *testing.T) {
	cases := []struct {
		raw, source, id, target string
	}{
		{"https://store.steampowered.com/app/123456/Some_Game/", "steam", "123456", "https://store.steampowered.com/app/123456/"},
		{"https://steamcommunity.com/app/654321", "steam", "654321", "https://store.steampowered.com/app/654321/"},
		{"steam:777", "steam", "777", "https://store.steampowered.com/app/777/"},
		{"https://vndb.org/v12345", "vndb", "12345", "https://vndb.org/v12345"},
		{"v12345", "vndb", "12345", "https://vndb.org/v12345"},
		{"vndb:v999", "vndb", "999", "https://vndb.org/v999"},
	}
	for _, tc := range cases {
		source, id, target, err := parseSource(tc.raw)
		if err != nil {
			t.Fatalf("parseSource(%q) error: %v", tc.raw, err)
		}
		if source != tc.source || id != tc.id || target != tc.target {
			t.Fatalf("parseSource(%q) = (%q,%q,%q), want (%q,%q,%q)", tc.raw, source, id, target, tc.source, tc.id, tc.target)
		}
	}
}

func TestParseAndFetchSteam(t *testing.T) {
	body := []byte(`{"123":{"success":true,"data":{
		"name":"Steam Game",
		"short_description":"Short <b>description</b>",
		"detailed_description":"<p>Long description</p>",
		"developers":["Dev A","Dev B"],
		"publishers":["Pub C"],
		"release_date":{"date":"12 Mar, 2021"},
		"genres":[{"description":"RPG"},{"description":"Indie"},{"description":"RPG"}]
	}}}`)
	meta, err := parseSteam(body, "123")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Source != "steam" || meta.SourceURL != "https://store.steampowered.com/app/123/" {
		t.Fatalf("source = %+v", meta)
	}
	if meta.Title != "Steam Game" || meta.Description != "Short description" {
		t.Fatalf("title/desc = %q / %q", meta.Title, meta.Description)
	}
	if meta.Developer != "Dev A / Dev B" || meta.Publisher != "Pub C" || meta.ReleaseDate != "12 Mar, 2021" {
		t.Fatalf("metadata = %+v", meta)
	}
	if strings.Join(meta.Tags, ",") != "RPG,Indie" {
		t.Fatalf("tags = %v", meta.Tags)
	}
	if _, err := parseSteam([]byte(`{"123":{"success":false}}`), "123"); err == nil {
		t.Fatalf("expected parse failure")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("appids") != "123" {
			t.Errorf("unexpected appids query: %s", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, string(body))
	}))
	defer srv.Close()
	f := NewFetcher("")
	f.Client = srv.Client()
	f.SteamAPIBase = srv.URL
	got, err := f.Fetch(context.Background(), "steam:123")
	if err != nil || got.Title != "Steam Game" {
		t.Fatalf("fetch steam = %+v, err=%v", got, err)
	}
}

func TestParseAndFetchVNDB(t *testing.T) {
	body := []byte(`{"results":[{
		"id":"v12345",
		"title":"Visual Novel",
		"description":"[url=https://vndb.org]Link[/url] [b]Bold[/b] line[br]next &amp; end",
		"released":"2020-04-01",
		"developers":[{"name":"Studio X"}],
		"tags":[{"name":"Drama","rating":2.5},{"name":"Romance","rating":3.0},{"name":"Drama","rating":1.0}]
	}]}`)
	meta, err := parseVNDB(body, "12345")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Source != "vndb" || meta.SourceURL != "https://vndb.org/v12345" {
		t.Fatalf("source = %+v", meta)
	}
	if meta.Title != "Visual Novel" || meta.Developer != "Studio X" || meta.ReleaseDate != "2020-04-01" {
		t.Fatalf("metadata = %+v", meta)
	}
	if meta.Description != "Link Bold line\nnext & end" {
		t.Fatalf("description = %q", meta.Description)
	}
	if strings.Join(meta.Tags, ",") != "Romance,Drama" {
		t.Fatalf("tags = %v", meta.Tags)
	}
	if _, err := parseVNDB([]byte(`{"results":[]}`), "1"); err == nil {
		t.Fatalf("expected parse failure")
	}

	var sent map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/vn" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &sent)
		_, _ = io.WriteString(w, string(body))
	}))
	defer srv.Close()
	f := NewFetcher("")
	f.Client = srv.Client()
	f.VNDBAPIBase = srv.URL
	got, err := f.Fetch(context.Background(), "https://vndb.org/v12345")
	if err != nil || got.Title != "Visual Novel" {
		t.Fatalf("fetch vndb = %+v, err=%v", got, err)
	}
	if sent["fields"] == nil {
		t.Fatalf("expected VNDB query payload, got %v", sent)
	}
}
