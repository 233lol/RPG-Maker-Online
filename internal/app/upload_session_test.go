package app

import (
	"io"
	"net/http"
	"os"
	"sync"
	"testing"
)

func TestConcurrentUploadChunksAtSameOffsetAreSerialized(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	sess, err := env.store.CreateUploadSession(1, env.game.ID, "race.rpgsave", 0, 4, "game", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(env.app.uploadsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.app.uploadPartPath(sess.ID), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	payloads := [][]byte{[]byte("aa"), []byte("bb")}
	statuses := make([]int, len(payloads))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, payload := range payloads {
		wg.Add(1)
		go func(i int, payload []byte) {
			defer wg.Done()
			<-start
			headers := map[string]string{
				"Origin":             "http://" + host,
				"X-RMO-Chunk-Offset": "0",
			}
			res := env.request(http.MethodPut, host, "/_rmo/api/uploads/"+sess.ID, payload, []*http.Cookie{rt}, headers)
			statuses[i] = res.StatusCode
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}(i, payload)
	}
	close(start)
	wg.Wait()
	okIdx := -1
	conflicts := 0
	for i, status := range statuses {
		switch status {
		case http.StatusOK:
			if okIdx >= 0 {
				t.Fatalf("multiple chunks succeeded: %v", statuses)
			}
			okIdx = i
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected chunk statuses: %v", statuses)
		}
	}
	if okIdx < 0 || conflicts != 1 {
		t.Fatalf("chunk statuses = %v, want one 200 and one 409", statuses)
	}
	got, err := os.ReadFile(env.app.uploadPartPath(sess.ID))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payloads[okIdx]) {
		t.Fatalf("part content = %q, want %q", got, payloads[okIdx])
	}
	current, err := env.store.GetUploadSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Received != 2 {
		t.Fatalf("received = %d, want 2", current.Received)
	}
}
