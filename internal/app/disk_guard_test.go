package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDiskGuardRejectsWritesAndReportsOverview(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	if !env.app.diskStatus().Checked {
		t.Skip("filesystem free space is not available on this platform")
	}
	host := env.game.Key + ".localhost"
	_, rt := env.launchRuntime()

	// Force the reserve above any real free space to simulate a nearly full data dir.
	env.app.cfg.MinFreeDiskMB = 1 << 30
	st := env.app.diskStatus()
	if !st.Low || st.FreeBytes <= 0 || st.MinFreeBytes != int64(1<<30)<<20 {
		t.Fatalf("unexpected low disk status: %+v", st)
	}

	// Admin overview exposes the status.
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, []*http.Cookie{env.cookie}, nil)
	var overview AdminOverview
	if err := json.NewDecoder(res.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 || overview.Disk == nil || !overview.Disk.Low || overview.Disk.MinFreeBytes != st.MinFreeBytes {
		t.Fatalf("overview disk status=%d %+v", res.StatusCode, overview.Disk)
	}

	// Runtime save writes are rejected with 507 and a localized message.
	res = env.request(http.MethodPut, host, "/_rmo/api/files/lowdisk.rpgsave", []byte("save-data"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": "http://" + host})
	body := readBody(t, res)
	if res.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("low-disk runtime save status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodPut, host, "/_rmo/api/files/lowdisk.rpgsave", []byte("save-data"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": "http://" + host, "Accept-Language": "en"})
	body = readBody(t, res)
	if res.StatusCode != http.StatusInsufficientStorage || !strings.Contains(body, "Insufficient server disk space") {
		t.Fatalf("low-disk english save status=%d body=%s", res.StatusCode, body)
	}

	// Snapshot creation and archive upload init are guarded too.
	res = env.request(http.MethodPost, "localhost", "/api/v1/games/"+jsonNumber(env.game.ID)+"/snapshots",
		jsonBody(t, map[string]any{"name": "low-disk"}), []*http.Cookie{env.cookie}, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("low-disk snapshot status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
		jsonBody(t, map[string]any{"filename": "game.zip", "size": 12345, "sha256": ""}),
		[]*http.Cookie{env.cookie}, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("low-disk archive upload init status=%d body=%s", res.StatusCode, body)
	}

	// Clearing the reserve restores writes.
	env.app.cfg.MinFreeDiskMB = 0
	if env.app.diskStatus().Low {
		t.Fatal("disk should not be low when protection is disabled")
	}
	res = env.request(http.MethodPut, host, "/_rmo/api/files/ok.rpgsave", []byte("save-data"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": "http://" + host})
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("save after clearing reserve status=%d body=%s", res.StatusCode, body)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/games/upload/init",
		jsonBody(t, map[string]any{"filename": "game.zip", "size": 16, "sha256": ""}),
		[]*http.Cookie{env.cookie}, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("archive upload init after clearing reserve status=%d body=%s", res.StatusCode, body)
	}
}
