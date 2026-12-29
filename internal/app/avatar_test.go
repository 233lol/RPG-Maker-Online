package app

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"testing"
)

func pngBytes(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	img.Set(0, 0, color.RGBA{R: 200, G: 40, B: 40, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func multipartAvatar(t *testing.T, field, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func TestUserAvatarUploadServeAndDelete(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	hdr := map[string]string{"Origin": "http://localhost"}

	body, ct := multipartAvatar(t, "avatar", "me.png", pngBytes(t, 16))
	hdr["Content-Type"] = ct
	res := env.request(http.MethodPost, "localhost", "/api/v1/me/avatar", body.Bytes(), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("upload avatar status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var updated struct {
		OK   bool `json:"ok"`
		User User `json:"user"`
	}
	if err := json.NewDecoder(res.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !updated.OK || updated.User.AvatarUpdatedAt == 0 {
		t.Fatalf("unexpected upload response: %+v", updated)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/avatar", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("get avatar status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	got := readBody(t, res)
	if res.Header.Get("Content-Type") != "image/png" || !bytes.Equal([]byte(got), pngBytes(t, 16)) {
		t.Fatalf("served avatar mismatch: ct=%s len=%d", res.Header.Get("Content-Type"), len(got))
	}
	etag := res.Header.Get("ETag")
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/avatar", nil, []*http.Cookie{env.cookie}, map[string]string{"If-None-Match": etag})
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("avatar etag status=%d", res.StatusCode)
	}
	res.Body.Close()

	// Status reflects the avatar version after upload.
	res = env.request(http.MethodGet, "localhost", "/api/v1/status", nil, []*http.Cookie{env.cookie}, nil)
	var status struct {
		User User `json:"user"`
	}
	_ = json.NewDecoder(res.Body).Decode(&status)
	res.Body.Close()
	if status.User.AvatarUpdatedAt != updated.User.AvatarUpdatedAt {
		t.Fatalf("status avatar timestamp=%d want %d", status.User.AvatarUpdatedAt, updated.User.AvatarUpdatedAt)
	}

	// Profile includes avatar timestamp.
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/profile", nil, []*http.Cookie{env.cookie}, nil)
	var profile UserProfile
	_ = json.NewDecoder(res.Body).Decode(&profile)
	res.Body.Close()
	if profile.AvatarUpdatedAt == 0 {
		t.Fatalf("profile missing avatar timestamp")
	}

	// Reject non-image content.
	badBody, badCT := multipartAvatar(t, "avatar", "a.txt", []byte("not an image"))
	hdr["Content-Type"] = badCT
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/avatar", badBody.Bytes(), []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("non-image upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Reject oversized images.
	hdr["Content-Type"] = "application/octet-stream"
	big := make([]byte, maxAvatarBytes+1)
	copy(big, pngBytes(t, 4))
	res = env.request(http.MethodPost, "localhost", "/api/v1/me/avatar", big, []*http.Cookie{env.cookie}, hdr)
	if res.StatusCode != 413 {
		t.Fatalf("oversized upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Delete restores the no-avatar state.
	res = env.request(http.MethodDelete, "localhost", "/api/v1/me/avatar", nil, []*http.Cookie{env.cookie}, map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("delete avatar status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", "/api/v1/users/1/avatar", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 404 {
		t.Fatalf("avatar after delete status=%d", res.StatusCode)
	}
	res.Body.Close()
}
