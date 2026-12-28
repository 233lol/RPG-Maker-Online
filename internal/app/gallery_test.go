package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGameGalleryUploadListServeDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	data := testPNG(t)
	base := "/api/v1/admin/games/" + jsonNumber(env.game.ID) + "/gallery"
	hdr := map[string]string{"Origin": "http://localhost", "Content-Type": "image/png"}

	// Raw upload with URL captions.
	res := env.request(http.MethodPost, "localhost", base+"?caption=", data, []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var added struct {
		Image GameGalleryImage `json:"image"`
	}
	_ = json.NewDecoder(res.Body).Decode(&added)
	res.Body.Close()
	if added.Image.ID == 0 || added.Image.ContentType != "image/png" || added.Image.Size != int64(len(data)) {
		t.Fatalf("unexpected image metadata: %+v", added.Image)
	}

	// Detail payload includes the gallery for players.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID), nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("detail status=%d", res.StatusCode)
	}
	var detail struct {
		Gallery []GameGalleryImage `json:"gallery"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if len(detail.Gallery) != 1 || detail.Gallery[0].ID != added.Image.ID {
		t.Fatalf("detail gallery = %+v", detail.Gallery)
	}

	// Image serving works for an authorized player and rejects missing IDs.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/gallery/"+jsonNumber(added.Image.ID), nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("serve status=%d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "image/png" {
		t.Fatalf("serve content-type=%q", ct)
	}
	if got := readBody(t, res); got != string(data) {
		t.Fatalf("served image bytes differ")
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/gallery/99999", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("missing image status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Caption update and deletion.
	jsonHdr := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	itemURL := base + "/" + jsonNumber(added.Image.ID)
	res = env.request(http.MethodPatch, "localhost", itemURL, jsonBody(t, map[string]string{"caption": "第一章"}), []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("patch caption status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base, nil, []*http.Cookie{env.cookie}, nil)
	var list struct {
		Images []GameGalleryImage `json:"images"`
	}
	_ = json.NewDecoder(res.Body).Decode(&list)
	res.Body.Close()
	if len(list.Images) != 1 || list.Images[0].Caption != "第一章" {
		t.Fatalf("caption update failed: %+v", list.Images)
	}
	res = env.request(http.MethodDelete, "localhost", itemURL, nil, []*http.Cookie{env.cookie}, jsonHdr)
	if res.StatusCode != 200 {
		t.Fatalf("delete status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Non-image payloads are rejected.
	res = env.request(http.MethodPost, "localhost", base, []byte("not an image"), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("invalid image status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Non-admin cannot upload.
	res = env.request(http.MethodPost, "localhost", base, data, nil, hdr)
	if res.StatusCode != 401 {
		t.Fatalf("anonymous upload status=%d", res.StatusCode)
	}
	res.Body.Close()
}
