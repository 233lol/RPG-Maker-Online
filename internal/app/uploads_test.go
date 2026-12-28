package app

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRuntimeChunkedUploadEnforcesGamePolicy(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}
	setConfig := func(cfg string) {
		if err := env.store.UpdateGameRuntimeConfig(env.game.ID, cfg); err != nil {
			t.Fatal(err)
		}
	}
	start := func(name string, size int64, encoding string, baseVersion int64) *http.Response {
		return env.request(http.MethodPost, host, "/_rmo/api/uploads",
			jsonBody(t, map[string]any{"name": name, "base_version": baseVersion, "total_size": size, "encoding": encoding}),
			cookies, headers)
	}
	put := func(id string, offset int64, body []byte) *http.Response {
		return env.request(http.MethodPut, host, "/_rmo/api/uploads/"+id, body, cookies,
			map[string]string{"X-RMO-Chunk-Offset": jsonNumber(offset), "Origin": "http://" + host})
	}

	setConfig(`{"disable_saves":true,"max_save_mb":1,"history_keep":2}`)
	res := start("blocked.rpgsave", 4, "", 0)
	if res.StatusCode != 403 {
		t.Fatalf("disabled upload start status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	setConfig(`{"disable_saves":false,"max_save_mb":1,"history_keep":2}`)
	res = start("too-big.rpgsave", 2<<20, "", 0)
	if res.StatusCode != 400 {
		t.Fatalf("over-limit upload start status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Gzip input fits under the per-game limit, but decoded data exceeds it.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(bytes.Repeat([]byte("a"), (1<<20)+1))
	_ = gw.Close()
	res = start("bomb.rpgsave", int64(gzBuf.Len()), "gzip", 0)
	var started struct {
		ID string `json:"id"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&started) != nil || started.ID == "" {
		t.Fatalf("gzip start status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = put(started.ID, 0, gzBuf.Bytes())
	if res.StatusCode != 413 {
		t.Fatalf("gzip decoded limit status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetUploadSession(started.ID); err != nil {
		t.Fatalf("failed finalize deleted upload session: %v", err)
	}

	// Disabling saves after a session starts blocks further chunks.
	data := []byte("abc")
	res = start("mid.rpgsave", int64(len(data)), "", 0)
	var mid struct {
		ID string `json:"id"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&mid) != nil || mid.ID == "" {
		t.Fatalf("mid start status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	setConfig(`{"disable_saves":true,"max_save_mb":1,"history_keep":2}`)
	res = put(mid.ID, 0, data)
	if res.StatusCode != 403 {
		t.Fatalf("disabled mid-upload status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetUploadSession(mid.ID); err != nil {
		t.Fatalf("disabled chunk deleted upload session: %v", err)
	}
	setConfig(`{"disable_saves":false,"max_save_mb":1,"history_keep":2}`)

	// history_keep=2 overrides the global default when finalizing uploads.
	for i := 1; i <= 3; i++ {
		data := []byte(strings.Repeat("v", i))
		res = start("history.rpgsave", int64(len(data)), "", int64(i-1))
		var s struct {
			ID string `json:"id"`
		}
		if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&s) != nil {
			t.Fatalf("history start %d status=%d body=%s", i, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
		res = put(s.ID, 0, data)
		body := readBody(t, res)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("history chunk %d status=%d body=%s", i, res.StatusCode, body)
		}
	}
	f, err := env.store.GetSaveFileByName(1, env.game.ID, "history.rpgsave")
	if err != nil {
		t.Fatal(err)
	}
	revs, err := env.store.ListRevisions(f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 {
		t.Fatalf("revisions = %d, want 2 (per-game history_keep)", len(revs))
	}
	env.app.uploadSessionMu.Lock()
	locks := len(env.app.uploadSessionLocks)
	env.app.uploadSessionMu.Unlock()
	if locks != 0 {
		t.Fatalf("uploadSessionLocks retained %d entries", locks)
	}
}

func TestRuntimeChunkedUploadResumeAndFinalize(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	cookies := []*http.Cookie{rt}
	start := func() (string, int64) {
		res := env.request(http.MethodPost, host, "/_rmo/api/uploads",
			jsonBody(t, map[string]any{"name": "chunk.rpgsave", "base_version": 0, "total_size": 10}),
			cookies, map[string]string{"Content-Type": "application/json", "Origin": "http://" + host})
		if res.StatusCode != 200 {
			t.Fatalf("start upload status=%d body=%s", res.StatusCode, readBody(t, res))
		}
		var out struct {
			ID       string `json:"id"`
			Received int64  `json:"received"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return out.ID, out.Received
	}
	id, received := start()
	if received != 0 || id == "" {
		t.Fatalf("start upload = id=%q received=%d", id, received)
	}
	putChunk := func(id string, offset int64, body string) *http.Response {
		return env.request(http.MethodPut, host, "/_rmo/api/uploads/"+id, []byte(body), cookies,
			map[string]string{"X-RMO-Chunk-Offset": jsonNumber(offset), "Origin": "http://" + host})
	}
	res := putChunk(id, 0, "1234")
	var progress struct {
		Received  int64 `json:"received"`
		Completed bool  `json:"completed"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&progress) != nil {
		t.Fatalf("first chunk status=%d", res.StatusCode)
	}
	res.Body.Close()
	if progress.Received != 4 || progress.Completed {
		t.Fatalf("first chunk progress=%+v", progress)
	}
	// Restarting with the same parameters resumes from the received offset.
	id2, received2 := start()
	if id2 != id || received2 != 4 {
		t.Fatalf("resume got id=%q received=%d, want id=%q received=4", id2, received2, id)
	}
	// Mismatched offset reports the expected offset instead of corrupting data.
	res = putChunk(id, 2, "xxxx")
	if res.StatusCode != 409 {
		t.Fatalf("offset mismatch status=%d, want 409", res.StatusCode)
	}
	res.Body.Close()
	res = putChunk(id, 4, "567890")
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&progress) != nil {
		t.Fatalf("final chunk status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if progress.Received != 10 || !progress.Completed {
		t.Fatalf("final chunk progress=%+v", progress)
	}
	res = env.request(http.MethodGet, host, "/_rmo/api/files/chunk.rpgsave", nil, cookies, nil)
	if res.StatusCode != 200 || readBody(t, res) != "1234567890" {
		t.Fatalf("saved chunked file mismatch status=%d", res.StatusCode)
	}

	// Gzip-encoded chunked upload decompresses on finalize.
	plain := []byte(strings.Repeat("chunked-gzip-save-", 100))
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(plain)
	_ = gw.Close()
	res = env.request(http.MethodPost, host, "/_rmo/api/uploads",
		jsonBody(t, map[string]any{"name": "chunkgz.rpgsave", "base_version": 0, "total_size": gzBuf.Len(), "encoding": "gzip"}),
		cookies, map[string]string{"Content-Type": "application/json", "Origin": "http://" + host})
	var gzStart struct {
		ID string `json:"id"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&gzStart) != nil || gzStart.ID == "" {
		t.Fatalf("gzip start status=%d", res.StatusCode)
	}
	res.Body.Close()
	res = putChunk(gzStart.ID, 0, gzBuf.String())
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&progress) != nil || !progress.Completed {
		t.Fatalf("gzip chunk finalize status=%d progress=%+v", res.StatusCode, progress)
	}
	res.Body.Close()
	res = env.request(http.MethodGet, host, "/_rmo/api/files/chunkgz.rpgsave", nil, cookies, nil)
	if res.StatusCode != 200 || readBody(t, res) != string(plain) {
		t.Fatalf("gzip chunked save mismatch status=%d", res.StatusCode)
	}
}
