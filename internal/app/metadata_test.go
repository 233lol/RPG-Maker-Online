package app

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"rpgmaker-online/internal/gamemeta"
)

type metadataRoundTripFunc func(*http.Request) (*http.Response, error)

func (f metadataRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestGameTextLimitsCountRunes(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	path := "/api/v1/games/" + jsonNumber(env.game.ID)
	patch := func(fields map[string]any) *http.Response {
		return env.request(http.MethodPatch, "localhost", path, jsonBody(t, fields), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}
	name120 := strings.Repeat("游", 120)
	res := patch(map[string]any{"name": name120, "description": strings.Repeat("简", 2000), "tags": strings.Repeat("签", 200)})
	if res.StatusCode != 200 {
		t.Fatalf("120-rune name patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"name": strings.Repeat("游", 121)})
	if res.StatusCode != 400 {
		t.Fatalf("121-rune name status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = patch(map[string]any{"description": strings.Repeat("简", 2001)})
	if res.StatusCode != 400 {
		t.Fatalf("2001-rune description status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

func TestGameMetadataPatchIsAtomic(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	if env.store.isPostgres() {
		t.Skip("SQLite trigger-based rollback assertion")
	}
	before, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`CREATE TRIGGER fail_game_tags BEFORE INSERT ON game_tags BEGIN SELECT RAISE(ABORT, 'forced tag failure'); END`); err != nil {
		t.Fatal(err)
	}
	defer env.store.db.Exec(`DROP TRIGGER IF EXISTS fail_game_tags`)
	res := env.request(http.MethodPatch, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID),
		jsonBody(t, map[string]any{
			"name":           "Should Roll Back",
			"description":    "rolled back",
			"localized_tags": []map[string]any{{"key": "rollback", "names": map[string]string{"und": "Rollback"}}},
		}), []*http.Cookie{env.cookie}, extraJSONHeaders)
	body := readBody(t, res)
	res.Body.Close()
	if res.StatusCode != 500 {
		t.Fatalf("forced patch status=%d body=%s, want 500", res.StatusCode, body)
	}
	after, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != before.Name || after.Description != before.Description {
		t.Fatalf("metadata partially updated after failed patch: name=%q desc=%q", after.Name, after.Description)
	}
	tags, err := env.store.GetGameTags(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 0 {
		t.Fatalf("tags partially updated after failed patch: %+v", tags)
	}
}

func TestGameMetadataFieldsUpdateAndFetch(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gamePath := "/api/v1/games/" + jsonNumber(env.game.ID)
	adminHeaders := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	// PATCH metadata fields.
	res := env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"name":         "Metadata Game",
		"description":  "Updated desc",
		"tags":         "RPG 奇幻",
		"developer":    "Studio A",
		"publisher":    "Publisher B",
		"release_date": "2024-05-06",
		"source_url":   "https://bgm.tv/subject/12345",
	}), []*http.Cookie{env.cookie}, adminHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("patch metadata status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var patched struct {
		Game Game `json:"game"`
	}
	if err := json.NewDecoder(res.Body).Decode(&patched); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if patched.Game.Developer != "Studio A" || patched.Game.Publisher != "Publisher B" ||
		patched.Game.ReleaseDate != "2024-05-06" || patched.Game.SourceURL != "https://bgm.tv/subject/12345" ||
		patched.Game.Tags != "RPG 奇幻" {
		t.Fatalf("patched game metadata = %+v", patched.Game)
	}

	// Game list and detail responses include the new fields.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list status=%d", res.StatusCode)
	}
	var list struct {
		Games []map[string]any `json:"games"`
	}
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(list.Games) != 1 || list.Games[0]["developer"] != "Studio A" || list.Games[0]["publisher"] != "Publisher B" ||
		list.Games[0]["release_date"] != "2024-05-06" || list.Games[0]["source_url"] != "https://bgm.tv/subject/12345" {
		t.Fatalf("list game fields = %+v", list.Games)
	}

	// Invalid source URL is rejected and partial PATCH preserves other fields.
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"developer": "Only Developer",
	}), []*http.Cookie{env.cookie}, adminHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("partial patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	got, _ := env.store.GetGame(env.game.ID)
	if got.Developer != "Only Developer" || got.Publisher != "Publisher B" || got.SourceURL != "https://bgm.tv/subject/12345" {
		t.Fatalf("partial patch changed other fields: %+v", got)
	}
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"source_url": "javascript:alert(1)",
	}), []*http.Cookie{env.cookie}, adminHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("invalid source_url status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Replace the fetcher with a deterministic in-memory transport so tests do
	// not touch the network.
	env.app.metadataFetcher = &gamemeta.Fetcher{
		BangumiAPIBase: "https://api.bgm.tv",
		Client: &http.Client{Transport: metadataRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body, contentType string
			switch {
			case r.URL.Host == "api.bgm.tv":
				body = `{"id":12345,"name":"Original","name_cn":"中文标题","date":"2024-05-06","summary":"简介","tags":[{"name":"RPG","count":5},{"name":"剧情","count":2}],"infobox":[{"key":"开发商","value":"厂商甲"},{"key":"发行商","value":"发行乙"}]}`
				contentType = "application/json"
			case strings.HasSuffix(r.URL.Host, "dlsite.com"):
				body = `<html><head><script type="application/ld+json">{"@type":"Product","name":"DL作品","description":"说明","brand":{"name":"DL社团"}}</script></head><body><dt>販売日</dt><dd>2020年1月2日</dd><dt>ジャンル</dt><dd><a>RPG</a><a>同人</a></dd><div class="c-productContent__text">DL简介<br />第二行</div></body></html>`
				contentType = "text/html"
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found")), Header: http.Header{}, Request: r}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{contentType}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		})},
	}

	fetchHeaders := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/metadata/fetch", jsonBody(t, map[string]string{"url": "https://bgm.tv/subject/12345"}), []*http.Cookie{env.cookie}, fetchHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("fetch bangumi status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var fetched struct {
		Metadata gamemeta.Result `json:"metadata"`
	}
	if err := json.NewDecoder(res.Body).Decode(&fetched); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if fetched.Metadata.Title != "中文标题" || fetched.Metadata.Developer != "厂商甲" || fetched.Metadata.Publisher != "发行乙" ||
		fetched.Metadata.ReleaseDate != "2024-05-06" || len(fetched.Metadata.Tags) != 2 || fetched.Metadata.SourceURL != "https://bgm.tv/subject/12345" {
		t.Fatalf("fetched bangumi metadata = %+v", fetched.Metadata)
	}

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/metadata/fetch", jsonBody(t, map[string]string{"url": "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html"}), []*http.Cookie{env.cookie}, fetchHeaders)
	if res.StatusCode != 200 {
		t.Fatalf("fetch dlsite status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	fetched.Metadata = gamemeta.Result{}
	if err := json.NewDecoder(res.Body).Decode(&fetched); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if fetched.Metadata.Title != "DL作品" || fetched.Metadata.Developer != "DL社团" || fetched.Metadata.ReleaseDate != "2020-01-02" ||
		fetched.Metadata.Description != "DL简介\n第二行" {
		t.Fatalf("fetched dlsite metadata = %+v", fetched.Metadata)
	}

	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/metadata/fetch", jsonBody(t, map[string]string{"url": "https://example.com/item"}), []*http.Cookie{env.cookie}, fetchHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("unsupported source status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/metadata/fetch", jsonBody(t, map[string]string{"url": ""}), []*http.Cookie{env.cookie}, fetchHeaders)
	if res.StatusCode != 400 {
		t.Fatalf("empty url status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Admin-only: regular user cannot call metadata fetch.
	createUserViaAdmin(t, env, "metauser", "password123", "user")
	res = env.request(http.MethodPost, "localhost", "/api/v1/login", jsonBody(t, map[string]string{"username": "metauser", "password": "password123"}), nil, map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("user login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	userCookie := findCookie(res.Cookies(), sessionCookie)
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/metadata/fetch", jsonBody(t, map[string]string{"url": "https://bgm.tv/subject/1"}), []*http.Cookie{userCookie}, fetchHeaders)
	if res.StatusCode != 403 {
		t.Fatalf("non-admin metadata fetch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
