package app

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLocalFileHashesETagCandidates(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	md5Hex := func(data []byte) string {
		sum := md5.Sum(data)
		return hex.EncodeToString(sum[:])
	}

	small := bytes.Repeat([]byte("small-payload-"), 128)
	smallPath := write("small.bin", small)
	whole, etags, err := localFileHashes(smallPath, int64(len(small)))
	if err != nil {
		t.Fatal(err)
	}
	wantWhole := md5Hex(small)
	if whole != wantWhole || len(etags) != 1 || etags[0] != `"`+wantWhole+`"` {
		t.Fatalf("small hashes: whole=%q etags=%v want=%q", whole, etags, wantWhole)
	}

	// Exactly one part stays a single-part upload; >1 part also exposes the
	// standard AWS multipart ETag `<md5(part-md5s)>-<parts>`.
	boundary := bytes.Repeat([]byte{0xab}, s3UploadPartSize)
	boundaryPath := write("boundary.bin", boundary)
	_, etags, err = localFileHashes(boundaryPath, int64(len(boundary)))
	if err != nil {
		t.Fatal(err)
	}
	if len(etags) != 1 || etags[0] != `"`+md5Hex(boundary)+`"` {
		t.Fatalf("boundary etags=%v", etags)
	}

	part1 := bytes.Repeat([]byte("a"), s3UploadPartSize)
	part2 := bytes.Repeat([]byte("b"), 12345)
	big := append(append([]byte{}, part1...), part2...)
	bigPath := write("big.bin", big)
	whole, etags, err = localFileHashes(bigPath, int64(len(big)))
	if err != nil {
		t.Fatal(err)
	}
	if whole != md5Hex(big) {
		t.Fatalf("big whole=%q want=%q", whole, md5Hex(big))
	}
	sum1 := md5.Sum(part1)
	sum2 := md5.Sum(part2)
	final := md5.Sum(append(sum1[:], sum2[:]...))
	wantMultipart := `"` + hex.EncodeToString(final[:]) + `-2"`
	if len(etags) != 2 || etags[0] != `"`+whole+`"` || etags[1] != wantMultipart {
		t.Fatalf("big etags=%v want multipart=%q", etags, wantMultipart)
	}
}

func TestUploadProgressFileSeekReadAtProgress(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("0123456789abcdef"), (3<<20)/16)
	p := filepath.Join(dir, "progress.bin")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var updates []int64
	pf := &uploadProgressFile{f: f, onBytes: func(done int64) { updates = append(updates, done) }}
	if end, err := pf.Seek(0, io.SeekEnd); err != nil || end != int64(len(data)) {
		t.Fatalf("seek end=%d err=%v", end, err)
	}
	chunk := make([]byte, 512<<10)
	for off := int64(0); off < int64(len(data)); off += int64(len(chunk)) {
		n, err := pf.ReadAt(chunk, off)
		if err != nil && err != io.EOF {
			t.Fatalf("readAt off=%d: %v", off, err)
		}
		if n != len(chunk) {
			t.Fatalf("readAt off=%d n=%d", off, n)
		}
	}
	if len(updates) < 2 || updates[len(updates)-1] > int64(len(data)) {
		t.Fatalf("progress updates=%v size=%d", updates, len(data))
	}
	for i := 1; i < len(updates); i++ {
		if updates[i] < updates[i-1] {
			t.Fatalf("non-monotonic progress updates=%v", updates)
		}
	}
}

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
