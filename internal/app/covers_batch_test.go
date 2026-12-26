package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"rpgmaker-online/internal/gamemeta"
)

func testCoverPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 60, 40))
	for y := 0; y < 40; y++ {
		for x := 0; x < 60; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 6), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAdminBatchCoverFillAndCrop(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	data := testCoverPNG(t)
	env.app.metadataFetcher = &gamemeta.Fetcher{
		Client: &http.Client{Transport: metadataRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "img.example.test" {
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("not found")), Request: r}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"image/png"}},
				Body:       io.NopCloser(bytes.NewReader(data)),
				Request:    r,
			}, nil
		})},
	}
	page := gamemeta.Page{
		Source: "dlsite", SourceKey: "RJ000001", SourceURL: "https://www.dlsite.com/example",
		Languages: map[string]gamemeta.LanguageContent{
			gamemeta.LangJaJP: {Title: "Test", Images: []string{"https://img.example.test/cover.png"}},
		},
	}
	if err := env.store.SaveGameSourcePage(env.game.ID, page); err != nil {
		t.Fatal(err)
	}

	batch := func(body any) *http.Response {
		return env.request(http.MethodPost, "localhost", "/api/v1/admin/games/batch", jsonBody(t, body), []*http.Cookie{env.cookie}, extraJSONHeaders)
	}

	res := batch(map[string]any{"ids": []int64{env.game.ID}, "cover_action": "fill"})
	if res.StatusCode != 200 {
		t.Fatalf("fill status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		Updated int `json:"updated"`
		Results []struct {
			ID    int64  `json:"id"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	mustJSON(t, res, &out)
	if out.Updated != 1 || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("fill result = %+v", out)
	}
	got, ct, err := env.store.GetGameCover(env.game.ID)
	if err != nil || ct != "image/png" || !bytes.Equal(got, data) {
		t.Fatalf("filled cover len=%d ct=%s err=%v", len(got), ct, err)
	}

	res = batch(map[string]any{"ids": []int64{env.game.ID}, "cover_action": "crop", "cover_aspect": "1:1"})
	if res.StatusCode != 200 {
		t.Fatalf("crop status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	mustJSON(t, res, &out)
	if out.Updated != 1 || len(out.Results) != 1 || !out.Results[0].OK {
		t.Fatalf("crop result = %+v", out)
	}
	cropped, _, err := env.store.GetGameCover(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	img, _, err := image.Decode(bytes.NewReader(cropped))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 40 || b.Dy() != 40 {
		t.Fatalf("cropped size = %dx%d, want 40x40", b.Dx(), b.Dy())
	}

	// Cropping a game without a cover reports a per-item failure.
	var other Game
	other, err = env.store.CreateGame(Game{Name: "No Cover", Key: "nocover", Engine: "mv", Enabled: true, RootPath: "/tmp/nocover"})
	if err != nil {
		t.Fatal(err)
	}
	res = batch(map[string]any{"ids": []int64{other.ID}, "cover_action": "crop"})
	if res.StatusCode != 200 {
		t.Fatalf("crop missing status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	mustJSON(t, res, &out)
	if out.Results[0].OK || !strings.Contains(out.Results[0].Error, "没有自定义封面") {
		t.Fatalf("missing cover result = %+v", out.Results[0])
	}
	res = batch(map[string]any{"ids": []int64{env.game.ID}, "cover_action": "crop", "cover_aspect": "bad"})
	if res.StatusCode != 400 {
		t.Fatalf("invalid aspect status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Clear still works through the same action field.
	res = batch(map[string]any{"ids": []int64{env.game.ID}, "cover_action": "clear"})
	if res.StatusCode != 200 {
		t.Fatalf("clear status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if env.store.HasGameCover(env.game.ID) {
		t.Fatal("cover still present after clear")
	}
}
