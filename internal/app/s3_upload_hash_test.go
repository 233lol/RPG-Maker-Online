package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestS3UploadReuploadsSameSizeChangedContent(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "test-bucket")
	attachTestS3(t, env, srv, "test-bucket", "rmo/games")
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	idPath := "/api/v1/admin/games/" + jsonNumber(env.game.ID)
	orig, err := env.store.GetGame(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitJob := func() S3UploadProgress {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			res := env.request(http.MethodGet, "localhost", idPath+"/upload-s3", nil, cookie, nil)
			var out struct {
				Job *S3UploadProgress `json:"job"`
			}
			_ = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			if out.Job == nil {
				t.Fatal("upload job disappeared")
			}
			if out.Job.Status != "running" && out.Job.Status != "verifying" {
				return *out.Job
			}
			if time.Now().After(deadline) {
				t.Fatalf("upload job timed out: %+v", *out.Job)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	startUpload := func() S3UploadProgress {
		t.Helper()
		res := env.request(http.MethodPost, "localhost", idPath+"/upload-s3", nil, cookie, jsonHeaders())
		body := readBody(t, res)
		if res.StatusCode != 202 {
			t.Fatalf("start upload status=%d body=%s", res.StatusCode, body)
		}
		return waitJob()
	}

	first := startUpload()
	if first.Status != "done" {
		t.Fatalf("first upload = %+v", first)
	}
	// Put the game back on local storage so the upload runs again over the
	// same object prefix (simulating a rerun after fixing a failed upload).
	if _, err := env.store.db.Exec(
		`UPDATE games SET storage_kind=?, storage_backend_id=?, s3_bucket=?, s3_prefix=?, web_prefix=?, root_path=?, web_root=? WHERE id=?`,
		orig.StorageKind, orig.BackendID, orig.S3Bucket, orig.S3Prefix, orig.WebPrefix, orig.RootPath, orig.WebRoot, orig.ID,
	); err != nil {
		t.Fatal(err)
	}
	env.app.clearGameCaches()

	indexPath := filepath.Join(env.gameDir, "www", "index.html")
	oldContent, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	newContent := bytes.Replace(oldContent, []byte("Fixture"), []byte("Changed"), 1)
	if len(newContent) != len(oldContent) || bytes.Equal(newContent, oldContent) {
		t.Fatalf("test replacement must keep size: %q", newContent)
	}
	if err := os.WriteFile(indexPath, newContent, 0o644); err != nil {
		t.Fatal(err)
	}

	second := startUpload()
	if second.Status != "done" {
		t.Fatalf("second upload = %+v", second)
	}
	if second.UploadedFiles == 0 || second.SkippedFiles == second.TotalFiles {
		t.Fatalf("same-size changed file was skipped: %+v", second)
	}
	key := "rmo/games/" + env.game.Key + "/www/index.html"
	got, ok := fake.get(key)
	if !ok {
		t.Fatalf("remote object %s missing", key)
	}
	if !bytes.Equal(got, newContent) {
		t.Fatalf("remote content was not updated: got %q", got)
	}
}
