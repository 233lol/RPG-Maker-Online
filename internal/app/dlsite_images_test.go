package app

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"rpgmaker-online/internal/gamemeta"
)

func TestDlsiteImageModeSettingsAndPrimaryStorage(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	headers := jsonHeaders()
	cookie := []*http.Cookie{env.cookie}
	gamePath := "/api/v1/games/" + jsonNumber(env.game.ID)

	var settings struct {
		ImageMode string `json:"image_mode"`
	}
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/dlsite-settings", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("get settings status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if err := json.NewDecoder(res.Body).Decode(&settings); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if settings.ImageMode != dlsiteImageModeRemote {
		t.Fatalf("default mode = %q", settings.ImageMode)
	}

	imgURL := "https://img.dlsite.jp/modpub/images2/test/pic.png"
	imgData := []byte("\x89PNG\r\n\x1a\nfake-png-content")
	page := map[string]any{
		"source": "dlsite", "source_key": "RJ123456",
		"source_url": "https://www.dlsite.com/maniax/work/=/product_id/RJ123456.html",
		"fetched_at": 1700000000,
		"languages": map[string]any{
			"zh-CN": map[string]any{
				"title": "中文", "description": "简介", "developer": "社团", "release_date": "2024-01-02",
				"images":   []string{imgURL},
				"sections": []map[string]any{{"heading": "标题", "blocks": []map[string]any{{"type": "image", "url": imgURL}}}},
			},
		},
	}
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{"source_page": page}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("save page status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	var failFetch atomic.Bool
	var fetchCount atomic.Int32
	env.app.metadataFetcher = &gamemeta.Fetcher{
		Client: &http.Client{Transport: metadataRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			fetchCount.Add(1)
			if failFetch.Load() {
				return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(&emptyReader{}), Request: r}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"image/png"}},
				Body:       io.NopCloser(&bytesReader{data: imgData}),
				Request:    r,
			}, nil
		})},
	}

	// Remote-mode fallback endpoint proxies the original image without storage.
	res = env.request(http.MethodGet, "localhost", gamePath+"/dlsite/image?url="+imgURL, nil, cookie, nil)
	if res.StatusCode != 200 || readBody(t, res) != string(imgData) {
		t.Fatalf("remote image proxy status=%d", res.StatusCode)
	}

	// Create a local primary backend and switch image delivery to primary mode.
	root := filepath.Join(testTempDir(t), "primary")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{"name": "Primary Local", "kind": "local", "enabled": true, "root_path": root}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create backend status=%d body=%s", res.StatusCode, body)
	}
	backend := decodeBackendResponse(t, []byte(body))
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": backend.ID}), cookie, headers)
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("set primary status=%d body=%s", res.StatusCode, body)
	}

	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/dlsite-settings",
		jsonBody(t, map[string]any{"image_mode": "primary"}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("set primary mode status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Detail responses expose the active mode to the frontend.
	res = env.request(http.MethodGet, "localhost", gamePath, nil, cookie, nil)
	var detail struct {
		DlsiteImageMode string `json:"dlsite_image_mode"`
	}
	if err := json.NewDecoder(res.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if detail.DlsiteImageMode != dlsiteImageModePrimary {
		t.Fatalf("detail image mode = %q", detail.DlsiteImageMode)
	}

	// Saving the page while in primary mode may pre-cache images in the
	// background and serving also lazily caches them.
	res = env.request(http.MethodPatch, "localhost", gamePath, jsonBody(t, map[string]any{"source_page": page}), cookie, headers)
	if res.StatusCode != 200 {
		t.Fatalf("save page primary status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", gamePath+"/dlsite/image?url="+imgURL, nil, cookie, nil)
	gotBody := readBody(t, res)
	if res.StatusCode != 200 || gotBody != string(imgData) {
		t.Fatalf("primary image status=%d body=%q", res.StatusCode, gotBody)
	}
	if res.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("image content-type = %q", res.Header.Get("Content-Type"))
	}

	rel := dlsiteImageRel(env.game.ID, imgURL)
	abs := filepath.Join(root, filepath.FromSlash(rel))
	deadline := time.Now().Add(2 * time.Second)
	for {
		if data, err := os.ReadFile(abs); err == nil && string(data) == string(imgData) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("image was not stored in primary backend at %s", abs)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Once stored, serving does not depend on DLsite anymore.
	failFetch.Store(true)
	res = env.request(http.MethodGet, "localhost", gamePath+"/dlsite/image?url="+imgURL, nil, cookie, nil)
	gotBody = readBody(t, res)
	if res.StatusCode != 200 || gotBody != string(imgData) {
		t.Fatalf("stored image status=%d body=%q", res.StatusCode, gotBody)
	}

	// Invalid settings are rejected.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/dlsite-settings",
		jsonBody(t, map[string]any{"image_mode": "bogus"}), cookie, headers)
	if res.StatusCode != 400 {
		t.Fatalf("invalid mode status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Clearing the primary backend blocks selecting primary mode.
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/storage-backends/primary",
		jsonBody(t, map[string]any{"backend_id": 0}), cookie, headers)
	readBody(t, res)
	res = env.request(http.MethodPut, "localhost", "/api/v1/admin/dlsite-settings",
		jsonBody(t, map[string]any{"image_mode": "primary"}), cookie, headers)
	if res.StatusCode != 400 {
		t.Fatalf("primary mode without backend status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
}

type emptyReader struct{}

func (e *emptyReader) Read([]byte) (int, error) { return 0, io.EOF }

type bytesReader struct {
	data []byte
	pos  int
}

func (b *bytesReader) Read(p []byte) (int, error) {
	if b.pos >= len(b.data) {
		return 0, io.EOF
	}
	n := copy(p, b.data[b.pos:])
	b.pos += n
	return n, nil
}
