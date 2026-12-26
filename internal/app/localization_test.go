package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestGameLocalizedTagsAndSourcePagePersistence(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	gamePath := "/api/v1/games/" + jsonNumber(env.game.ID)
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}

	localizedTags := []map[string]any{
		{"key": "rpg", "names": map[string]string{"zh-CN": "RPG", "ja-JP": "ロールプレイング", "en-US": "RPG"}},
		{"key": "fantasy", "names": map[string]string{"zh-CN": "奇幻", "ja-JP": "ファンタジー", "en-US": "Fantasy"}},
	}
	page := map[string]any{
		"source": "dlsite", "source_key": "RJ123456",
		"source_url": "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html",
		"fetched_at": 1700000000,
		"tags":       localizedTags,
		"languages": map[string]any{
			"zh-CN": map[string]any{
				"title": "中文标题", "description": "中文简介", "developer": "社团",
				"release_date": "2024-01-02", "tags": []string{"RPG", "奇幻"},
				"info": []map[string]string{{"key": "分类", "value": "奇幻"}},
			},
			"en-US": map[string]any{
				"title": "English Title", "description": "English description", "developer": "Circle",
				"release_date": "2024-01-02", "tags": []string{"RPG", "Fantasy"},
				"info": []map[string]string{{"key": "Genre", "value": "Fantasy"}},
			},
		},
	}

	res := env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"tags":           "RPG 奇幻",
		"localized_tags": localizedTags,
		"source_page":    page,
	}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// List response includes language-neutral localized tags.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list status=%d", res.StatusCode)
	}
	var list struct {
		Games []struct {
			Tags          string         `json:"tags"`
			LocalizedTags []LocalizedTag `json:"localized_tags"`
		} `json:"games"`
	}
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(list.Games) != 1 || len(list.Games[0].LocalizedTags) != 2 {
		t.Fatalf("list localized tags = %+v", list.Games)
	}
	if list.Games[0].LocalizedTags[0].Names["ja-JP"] != "ロールプレイング" {
		t.Fatalf("localized tag names = %+v", list.Games[0].LocalizedTags[0])
	}

	// Detail response includes localized tags and the multi-language page.
	res = env.request(http.MethodGet, "localhost", gamePath, nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("detail status=%d", res.StatusCode)
	}
	var detail struct {
		LocalizedTags []LocalizedTag `json:"localized_tags"`
		SourcePage    *struct {
			Source    string `json:"source"`
			SourceKey string `json:"source_key"`
			Languages map[string]struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"languages"`
		} `json:"source_page"`
	}
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(detail.LocalizedTags) != 2 || detail.SourcePage == nil || detail.SourcePage.Source != "dlsite" {
		t.Fatalf("detail localization = %+v", detail)
	}
	if detail.SourcePage.Languages["zh-CN"].Title != "中文标题" || detail.SourcePage.Languages["en-US"].Description != "English description" {
		t.Fatalf("detail page languages = %+v", detail.SourcePage.Languages)
	}

	// Dedicated page endpoint returns the same stored snapshot.
	res = env.request(http.MethodGet, "localhost", gamePath+"/dlsite", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("dlsite endpoint status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// A partial metadata edit preserves localized tags and page content.
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"description": "Only description changed",
	}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("partial patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	tags, err := env.store.GetGameTags(env.game.ID)
	if err != nil || len(tags) != 2 {
		t.Fatalf("tags after partial patch = %+v err=%v", tags, err)
	}
	if pg, ok, err := env.store.GetGameSourcePage(env.game.ID); err != nil || !ok || pg.SourceKey != "RJ123456" {
		t.Fatalf("page after partial patch = %+v ok=%v err=%v", pg, ok, err)
	}

	// Editing the legacy tags string keeps localized names for tags that remain
	// and creates a manual entry for the newly added tag.
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"tags": "RPG 奇幻 新标签",
	}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("tags patch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	tags, _ = env.store.GetGameTags(env.game.ID)
	if len(tags) != 3 {
		t.Fatalf("merged tags = %+v", tags)
	}
	foundJA := false
	foundManual := false
	for _, tag := range tags {
		if tag.Names["ja-JP"] == "ロールプレイング" {
			foundJA = true
		}
		if tag.Names["und"] == "新标签" {
			foundManual = true
		}
	}
	if !foundJA || !foundManual {
		t.Fatalf("merged tags missing localized/manual entries: %+v", tags)
	}

	// Batch tag edits also keep localized entries.
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/batch", jsonBody(t, map[string]any{
		"ids": []int64{env.game.ID}, "tags_add": "批量标签", "tags_remove": "新标签",
	}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 200 {
		t.Fatalf("batch status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	tags, _ = env.store.GetGameTags(env.game.ID)
	if len(tags) != 3 {
		t.Fatalf("tags after batch = %+v", tags)
	}

	// Invalid page payloads are rejected.
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{
		"source_page": map[string]any{"source": "dlsite", "languages": map[string]any{}},
	}), []*http.Cookie{env.cookie}, headers)
	if res.StatusCode != 400 {
		t.Fatalf("invalid page status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}
