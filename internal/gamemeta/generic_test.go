package gamemeta

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseSourceRecognizesGetchuAndFANZA(t *testing.T) {
	cases := []struct{ raw, source, id, target string }{
		{"https://www.getchu.com/soft.phtml?id=123456", "getchu", "123456", "https://www.getchu.com/soft.phtml?id=123456"},
		{"getchu:654321", "getchu", "654321", "https://www.getchu.com/soft.phtml?id=654321"},
		{"https://www.dmm.co.jp/dc/doujin/-/detail/=/cid=d_123456/", "fanza", "d_123456", "https://www.dmm.co.jp/dc/doujin/-/detail/=/cid=d_123456/"},
		{"fanza:d_999", "fanza", "d_999", "https://www.dmm.co.jp/dc/doujin/-/detail/=/cid=d_999/"},
	}
	for _, tc := range cases {
		source, id, target, err := parseSource(tc.raw)
		if err != nil || source != tc.source || id != tc.id || target != tc.target {
			t.Fatalf("parseSource(%q) = (%q,%q,%q,%v), want %+v", tc.raw, source, id, target, err, tc)
		}
	}
}

func TestParseAndFetchGenericCatalog(t *testing.T) {
	body := []byte(`<html><head>
	<meta property="og:title" content="Generic Game">
	<meta property="og:description" content="HTML description">
	<script type="application/ld+json">{"@type":"Product","name":"Generic Game JP","description":"LD desc","datePublished":"2023-04-05","brand":{"name":"Brand X"},"genre":["RPG","Fantasy"]}</script>
	<title>Fallback title</title></head><body></body></html>`)
	meta, err := parseGenericCatalog(body, "getchu", "123456", "https://www.getchu.com/soft.phtml?id=123456")
	if err != nil {
		t.Fatal(err)
	}
	if meta.Source != "getchu" || meta.Title != "Generic Game JP" || meta.Description != "LD desc" ||
		meta.Developer != "Brand X" || meta.ReleaseDate != "2023-04-05" || strings.Join(meta.Tags, ",") != "RPG,Fantasy" {
		t.Fatalf("generic metadata = %+v", meta)
	}
	// HTML meta fallback when JSON-LD is absent.
	meta, err = parseGenericCatalog([]byte(`<html><head><meta name="description" content="Meta desc"><title>Only Title</title></head></html>`), "fanza", "d_1", canonicalFANZAURL("d_1"))
	if err != nil || meta.Title != "Only Title" || meta.Description != "Meta desc" || meta.SourceURL != canonicalFANZAURL("d_1") {
		t.Fatalf("generic meta fallback = %+v err=%v", meta, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<html><head><title>Served Title</title><meta property="og:description" content="Served desc"></head></html>`)
	}))
	defer srv.Close()
	f := NewFetcher("")
	f.Client = srv.Client()
	// Point the generic fetch at the test server by using parseSource-independent URL:
	meta, err = f.fetchGenericCatalog(context.Background(), srv.Client(), "fanza", "d_1", srv.URL)
	if err != nil || meta.Title != "Served Title" || meta.Description != "Served desc" {
		t.Fatalf("fetchGenericCatalog = %+v err=%v", meta, err)
	}
}

func TestSteamFetchBuildsLocalizedPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l := r.URL.Query().Get("l")
		title := map[string]string{"english": "English Title", "schinese": "中文标题", "japanese": "日本語タイトル"}[l]
		if title == "" {
			title = "English Title"
		}
		_, _ = io.WriteString(w, `{"420":{"success":true,"data":{"name":"`+title+`","short_description":"Desc `+l+`","genres":[{"description":"RPG"}]}}}`)
	}))
	defer srv.Close()
	f := NewFetcher("")
	f.Client = srv.Client()
	f.SteamAPIBase = srv.URL
	res, err := f.Fetch(context.Background(), "steam:420")
	if err != nil {
		t.Fatal(err)
	}
	if res.Page == nil || res.Page.Source != "steam" || len(res.Page.Languages) < 3 {
		t.Fatalf("steam page = %+v", res.Page)
	}
	if res.Page.Languages[LangZhCN].Title != "中文标题" || res.Page.Languages[LangEnUS].Title != "English Title" {
		t.Fatalf("steam languages = %+v", res.Page.Languages)
	}
}
