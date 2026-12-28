package app

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAdminStorageUsageReportAndCleanup(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	u, _ := env.store.GetUserByUsername("admin")
	data := []byte("save data for usage report")
	if _, err := env.store.ManagerPutSave(u.ID, env.game.ID, "file1.rpgsave", data, sha256bytes(data), "game", 3); err != nil {
		t.Fatal(err)
	}
	// Create an orphan blob and an expired upload session.
	if _, err := env.store.db.Exec(`INSERT INTO save_blobs(sha256,data,size) VALUES(?,?,?)`, "orphan-sha", []byte("orphan"), 6); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.db.Exec(`INSERT INTO upload_sessions(id,user_id,game_id,name,base_version,total_size,received,reason,encoding,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		"expired-upload", u.ID, env.game.ID, "big.rpgsave", 0, 100, 50, "game", "", now()-2*uploadSessionTTL); err != nil {
		t.Fatal(err)
	}

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/usage", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("usage status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var rep StorageUsageReport
	if err := json.NewDecoder(res.Body).Decode(&rep); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if rep.Totals.SaveBytes != int64(len(data)) || rep.Totals.SaveCount != 1 {
		t.Fatalf("totals = %+v", rep.Totals)
	}
	if len(rep.Games) != 1 || rep.Games[0].SaveBytes != int64(len(data)) || rep.Games[0].RevisionBytes != int64(len(data)) || rep.Games[0].TotalBytes != int64(2*len(data)) {
		t.Fatalf("games = %+v", rep.Games)
	}
	if len(rep.Users) != 1 || rep.Users[0].Username != "admin" || rep.Users[0].TotalBytes != int64(2*len(data)) {
		t.Fatalf("users = %+v", rep.Users)
	}
	found := map[string]CleanupSuggestion{}
	for _, sug := range rep.Suggestions {
		found[sug.ID] = sug
	}
	if found["orphan_blobs"].Count != 1 || found["orphan_blobs"].Bytes != 6 || found["orphan_blobs"].Action != "orphan_blobs" {
		t.Fatalf("orphan suggestion = %+v", found["orphan_blobs"])
	}
	if found["expired_uploads"].Count != 1 || found["expired_uploads"].Action != "expired_uploads" {
		t.Fatalf("expired suggestion = %+v", found["expired_uploads"])
	}

	// Cleanup action removes the orphan blob and expired upload session.
	hdrs := map[string]string{"Origin": "http://localhost", "Content-Type": "application/json"}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/usage/cleanup", jsonBody(t, map[string]string{"action": "orphan_blobs"}), []*http.Cookie{env.cookie}, hdrs)
	if res.StatusCode != 200 {
		t.Fatalf("cleanup orphan status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var cleaned struct {
		OK         bool  `json:"ok"`
		FreedBytes int64 `json:"freed_bytes"`
	}
	_ = json.NewDecoder(res.Body).Decode(&cleaned)
	res.Body.Close()
	if !cleaned.OK || cleaned.FreedBytes != 6 {
		t.Fatalf("orbit cleanup = %+v", cleaned)
	}
	var orphanLeft int
	_ = env.store.rdb().QueryRow(`SELECT COUNT(*) FROM save_blobs WHERE sha256=?`, "orphan-sha").Scan(&orphanLeft)
	if orphanLeft != 0 {
		t.Fatal("orphan blob was not removed")
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/usage/cleanup", jsonBody(t, map[string]string{"action": "expired_uploads"}), []*http.Cookie{env.cookie}, hdrs)
	if res.StatusCode != 200 {
		t.Fatalf("cleanup uploads status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	var sessionsLeft int
	_ = env.store.rdb().QueryRow(`SELECT COUNT(*) FROM upload_sessions WHERE id=?`, "expired-upload").Scan(&sessionsLeft)
	if sessionsLeft != 0 {
		t.Fatal("expired upload session was not removed")
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/usage/cleanup", jsonBody(t, map[string]string{"action": "bogus"}), []*http.Cookie{env.cookie}, hdrs)
	if res.StatusCode != 400 {
		t.Fatalf("invalid cleanup status=%d", res.StatusCode)
	}
	res.Body.Close()
}
