package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func randomTestSuffix(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

func pgTestBaseURL(t *testing.T) string {
	t.Helper()
	base := strings.TrimSpace(os.Getenv("RMO_TEST_PG_URL"))
	if base == "" {
		t.Skip("set RMO_TEST_PG_URL to run PostgreSQL integration tests")
	}
	if !isPostgresURL(base) {
		t.Fatalf("RMO_TEST_PG_URL must be a postgres:// URL")
	}
	return base
}

func newPGTestStore(t *testing.T) *Store {
	t.Helper()
	base := pgTestBaseURL(t)
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	schema := "rmo_test_" + randomTestSuffix(6)
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		admin.Close()
		t.Fatalf("create temp schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close()
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := OpenStoreWithURL(t.TempDir(), u.String())
	if err != nil {
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	return st
}

func newPGTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWithStore(t, func(string) (*Store, error) {
		return newPGTestStore(t), nil
	})
}

func TestPostgresRebindPlaceholders(t *testing.T) {
	cases := map[string]string{
		`SELECT * FROM t WHERE a=? AND b=?`:         `SELECT * FROM t WHERE a=$1 AND b=$2`,
		`SELECT '?' AS q, "a?b" FROM t WHERE x=?`:   `SELECT '?' AS q, "a?b" FROM t WHERE x=$1`,
		`SELECT 'it''s ?' FROM t WHERE x=? AND y=?`: `SELECT 'it''s ?' FROM t WHERE x=$1 AND y=$2`,
		`UPDATE t SET a=1`:                          `UPDATE t SET a=1`,
	}
	for in, want := range cases {
		if got := rebindPlaceholders(in); got != want {
			t.Errorf("rebindPlaceholders(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := OpenStoreWithURL(t.TempDir(), "mysql://root@localhost/db"); err == nil {
		t.Fatal("expected unsupported database URL error")
	}
}

func TestPostgresBackend(t *testing.T) {
	env := newPGTestEnv(t)
	if got := env.store.DatabaseDriver(); got != "postgres" {
		t.Fatalf("driver=%q, want postgres", got)
	}
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	hdr := jsonHeaders()
	gid := env.game.ID

	// Case-insensitive username lookup.
	res := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "ADMIN", "password": "password123"}), nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("case-insensitive login status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Runtime saves: put two files, overwrite one, then snapshot/export/restore.
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	rc := []*http.Cookie{rt}
	gameOrigin := "http://" + host
	putSave := func(base int, name, body string) {
		t.Helper()
		res := env.request(http.MethodPut, host, "/_rmo/api/files/"+name, []byte(body), rc,
			map[string]string{"X-RMO-Base-Version": jsonNumber(int64(base)), "Origin": gameOrigin})
		if res.StatusCode != 200 {
			t.Fatalf("PUT %s base=%d status=%d body=%s", name, base, res.StatusCode, readBody(t, res))
		}
		res.Body.Close()
	}
	putSave(0, "slot1.rpgsave", "first-save")
	putSave(0, "slot2.rpgsave", "second-save-content")
	putSave(1, "slot1.rpgsave", "first-save-v2")

	gamePath := "/api/v1/games/" + jsonNumber(gid)
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots",
		jsonBody(t, map[string]string{"name": "pg-snap", "note": "before boss"}), cookie, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("snapshot create status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var snapResp struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	_ = json.NewDecoder(res.Body).Decode(&snapResp)
	res.Body.Close()
	if snapResp.Snapshot.ID == 0 || snapResp.Snapshot.FileCount != 2 {
		t.Fatalf("snapshot=%+v", snapResp.Snapshot)
	}
	snapID := snapResp.Snapshot.ID
	for _, target := range []string{
		gamePath + "/saves",
		gamePath + "/saves/export",
		gamePath + "/snapshots",
		gamePath + "/snapshots/" + jsonNumber(snapID) + "/download",
	} {
		res = env.request(http.MethodGet, "localhost", target, nil, cookie, nil)
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("GET %s status=%d", target, res.StatusCode)
		}
	}
	putSave(2, "slot1.rpgsave", "first-save-v3")
	res = env.request(http.MethodPost, "localhost", gamePath+"/snapshots/"+jsonNumber(snapID)+"/restore", nil, cookie, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("snapshot restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Local save upload endpoint (multipart) and version conflict mapping.
	var body bytes.Buffer
	mw := multipartWriter(t, &body, "slot3.rpgsave", []byte("uploaded"))
	req := env.request(http.MethodPost, "localhost", gamePath+"/saves", body.Bytes(), cookie,
		map[string]string{"Content-Type": mw, "Origin": "http://localhost"})
	if req.StatusCode != 200 && req.StatusCode != 201 {
		t.Fatalf("multipart save upload status=%d body=%s", req.StatusCode, readBody(t, req))
	}
	req.Body.Close()

	// Reviews, announcement same-second updated_at bump, overview.
	res = env.request(http.MethodPut, "localhost", gamePath+"/review",
		jsonBody(t, map[string]any{"rating": 4, "comment": "pg review"}), cookie, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("review status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/announcements",
		jsonBody(t, map[string]any{"title": "notice", "body": "pg body", "level": "info"}), cookie, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("announcement create status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var annResp struct {
		Announcement Announcement `json:"announcement"`
	}
	_ = json.NewDecoder(res.Body).Decode(&annResp)
	res.Body.Close()
	annID := annResp.Announcement.ID
	firstUpdated := annResp.Announcement.UpdatedAt
	res = env.request(http.MethodPatch, "localhost", "/api/v1/admin/announcements/"+jsonNumber(annID),
		jsonBody(t, map[string]any{"title": "notice2"}), cookie, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("announcement update status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	_ = json.NewDecoder(res.Body).Decode(&annResp)
	res.Body.Close()
	if annResp.Announcement.UpdatedAt <= firstUpdated {
		t.Fatalf("announcement updated_at not bumped: %d -> %d", firstUpdated, annResp.Announcement.UpdatedAt)
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/overview", nil, cookie, nil)
	if res.StatusCode != 200 {
		t.Fatalf("overview status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var overview AdminOverview
	_ = json.NewDecoder(res.Body).Decode(&overview)
	res.Body.Close()
	if overview.Reviews != 1 || overview.Snapshots < 1 || overview.DBBytes <= 0 {
		t.Fatalf("overview=%+v", overview)
	}

	// Groups: lower(name) uniqueness and ordering.
	player, err := env.store.CreateUser("player_pg", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/groups",
		jsonBody(t, map[string]any{"name": "TeamA", "note": "", "user_ids": []int64{player.ID}}), cookie, hdr)
	if res.StatusCode != 201 {
		t.Fatalf("group create status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/groups",
		jsonBody(t, map[string]any{"name": "teama"}), cookie, hdr)
	if res.StatusCode != 409 {
		t.Fatalf("duplicate lowercase group status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	// Cover storage, plugin storage, runtime prefs, heartbeat, events and admin info.
	coverData := []byte("\x89PNG\r\n\x1a\npg-cover")
	if err := env.store.SetGameCover(gid, coverData, "image/png"); err != nil {
		t.Fatal(err)
	}
	if got, ct, err := env.store.GetGameCover(gid); err != nil || ct != "image/png" || !bytes.Equal(got, coverData) {
		t.Fatalf("cover=%q ct=%q err=%v", got, ct, err)
	}
	adminUser, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.ApplyStorageChanges(adminUser.ID, gid, []StorageChange{
		{Key: "k1", Value: strPtr("value-1"), BaseVersion: 0},
	}); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, host, "/_rmo/api/prefs",
		jsonBody(t, map[string]any{"prefs": map[string]any{"touch": true}}), rc,
		map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("prefs status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, host, "/_rmo/api/heartbeat", []byte(`{}`), rc,
		map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("heartbeat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodPost, host, "/_rmo/api/events",
		jsonBody(t, map[string]string{"level": "error", "message": "pg boom"}), rc,
		map[string]string{"Content-Type": "application/json", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("event status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, cookie, nil)
	var info map[string]any
	_ = json.NewDecoder(res.Body).Decode(&info)
	res.Body.Close()
	if info["database_driver"] != "postgres" {
		t.Fatalf("admin info database_driver=%v", info["database_driver"])
	}

	// PostgreSQL backups download as SQLite files and restore back into PG.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/backup", nil, cookie, nil)
	backupData, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || len(backupData) < 16 || !bytes.HasPrefix(backupData, []byte("SQLite format 3\x00")) {
		t.Fatalf("PG backup status=%d len=%d", res.StatusCode, len(backupData))
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", []byte("not-sqlite"), cookie, hdr)
	if res.StatusCode != 400 {
		t.Fatalf("PG invalid restore status=%d, want 400", res.StatusCode)
	}
	res.Body.Close()
	if _, err := env.store.CreateUser("extra_pg", "hash", "user"); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/admin/restore", backupData, cookie,
		map[string]string{"Content-Type": "application/octet-stream", "Origin": "http://localhost"})
	if res.StatusCode != 200 {
		t.Fatalf("PG restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.store.GetUserByUsername("extra_pg"); err == nil {
		t.Fatal("extra_pg survived PostgreSQL restore")
	}
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, cookie, nil)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("old session after PG restore status=%d, want 401", res.StatusCode)
	}
	res = env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil, hdr)
	if res.StatusCode != 200 {
		t.Fatalf("login after PG restore status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	if _, err := env.app.RunScheduledBackup(time.Now()); err != nil {
		t.Fatalf("scheduled backup on PG: %v", err)
	}
}
