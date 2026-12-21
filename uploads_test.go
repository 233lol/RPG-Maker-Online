package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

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
