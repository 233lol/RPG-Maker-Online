package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func issueRuntimeCookieForTest(t *testing.T, env *testEnv, g Game) *http.Cookie {
	t.Helper()
	token := randomToken(32)
	if err := env.store.CreateRuntimeSession(sha256hex(token), 1, g.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: runtimeCookie, Value: token, Path: "/"}
}

func TestS3OutageShowsFriendlyInaccessibleWithoutCrash(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "outage-bucket")
	attachTestS3(t, env, srv, "outage-bucket", "rmo/games")
	env.setupAndRegister()
	prefix := "rmo/games/outage"
	seed := map[string]string{
		"package.json":     `{"name":"outage","version":"1.0.0"}`,
		"index.html":       `<!doctype html><html><body><script src="js/rpg_core.js"></script></body></html>`,
		"js/rpg_core.js":   "window.RPGMAKER_NAME='MV';",
		"data/System.json": `{"gameTitle":"Outage Game"}`,
		"icon/icon.png":    "\x89PNG\r\n\x1a\nfake",
	}
	for rel, content := range seed {
		fake.put(prefix+"/"+rel, []byte(content))
	}
	g, _, err := env.app.RegisterGame("s3://outage-bucket/" + prefix)
	if err != nil {
		t.Fatal(err)
	}
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	// Normal state first.
	res := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(g.ID), nil, cookie, nil)
	var detail struct {
		StorageError string `json:"storage_error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || detail.StorageError != "" {
		t.Fatalf("online detail status=%d err=%q", res.StatusCode, detail.StorageError)
	}

	// Simulate the source going offline.
	fake.setFailAll(true)
	env.app.clearGameCaches()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(g.ID), nil, cookie, nil)
	detail.StorageError = ""
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(detail.StorageError, "无法访问") {
		t.Fatalf("offline detail status=%d storage_error=%q", res.StatusCode, detail.StorageError)
	}
	// Library still lists the game without surfacing server errors.
	res = env.request(http.MethodGet, "localhost", "/api/v1/games", nil, cookie, nil)
	listBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(listBody, `"key":"`+g.Key+`"`) {
		t.Fatalf("offline library list status=%d body=%s", res.StatusCode, listBody)
	}

	checkEndpoint := func(method, path, body string, wantStatus int) string {
		t.Helper()
		var raw []byte
		if body != "" {
			raw = []byte(body)
		}
		r := env.request(method, "localhost", path, raw, cookie, headers)
		text := readBody(t, r)
		if r.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, r.StatusCode, wantStatus, text)
		}
		return text
	}
	if body := checkEndpoint(http.MethodPost, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/refresh", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("refresh offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodPost, "/api/v1/admin/scan", `{"source":"s3","prefix":"rmo/games"}`, 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("scan offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodGet, "/api/v1/admin/storage-browse?source=s3", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("browse offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodGet, "/api/v1/games/"+jsonNumber(g.ID)+"/icon", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("icon offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodPost, "/launch/"+jsonNumber(g.ID), "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("launch offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodGet, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/check-storage", "", 200); !strings.Contains(body, "无法访问") || !strings.Contains(body, `"ok":false`) {
		t.Fatalf("check-storage offline body=%s", body)
	}
	if body := checkEndpoint(http.MethodGet, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/download?format=zip", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("download offline body=%s", body)
	}

	// Runtime host requests (index and assets) return a friendly 503 page.
	rt := issueRuntimeCookieForTest(t, env, g)
	host := g.Key + ".localhost"
	for _, asset := range []string{"/", "/js/rpg_core.js"} {
		r := env.request(http.MethodGet, host, asset, nil, []*http.Cookie{rt}, nil)
		text := readBody(t, r)
		if r.StatusCode != 503 || !strings.Contains(text, "无法访问") {
			t.Fatalf("runtime offline %s status=%d body=%s", asset, r.StatusCode, text)
		}
	}

	// Pack conversion fails asynchronously with the same friendly message.
	r := env.request(http.MethodPost, "localhost", "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack", []byte(`{"compress":"none"}`), cookie, headers)
	text := readBody(t, r)
	if r.StatusCode != 202 {
		t.Fatalf("pack start offline status=%d body=%s", r.StatusCode, text)
	}
	job := waitPackJob(t, env, g.ID)
	if job.Status != "failed" || !strings.Contains(job.Error, "无法访问") {
		t.Fatalf("offline pack job = %+v", job)
	}

	// Bringing the source back clears the status and allows normal operations.
	fake.setFailAll(false)
	env.app.clearGameCaches()
	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(g.ID), nil, cookie, nil)
	detail.StorageError = ""
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || detail.StorageError != "" {
		t.Fatalf("recovered detail status=%d storage_error=%q", res.StatusCode, detail.StorageError)
	}
	checkEndpoint(http.MethodPost, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/refresh", "", 200)
}

func TestSMBBackendOfflineShowsFriendlyInaccessible(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "离线共享", "kind": "smb", "enabled": true,
		"host": "127.0.0.1", "port": 1, "share": "games", "username": "u", "password": "p",
	})
	rel := "games/offline"
	g, err := env.store.CreateGame(Game{
		Key: "smboff", Name: "SMB Offline", Engine: "mv",
		RootPath: canonicalSMBRoot(backend.ID, rel), WebRoot: canonicalSMBWebRoot(backend.ID, rel, "www"),
		WebPrefix: "www", Enabled: true, StorageKind: storageKindSMB(), BackendID: backend.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	res := env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(g.ID), nil, cookie, nil)
	var detail struct {
		StorageError string `json:"storage_error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(detail.StorageError, "无法访问") {
		t.Fatalf("offline SMB detail status=%d err=%q", res.StatusCode, detail.StorageError)
	}
	check := func(method, path, body string, wantStatus int) string {
		t.Helper()
		var raw []byte
		if body != "" {
			raw = []byte(body)
		}
		r := env.request(method, "localhost", path, raw, cookie, headers)
		text := readBody(t, r)
		if r.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, r.StatusCode, wantStatus, text)
		}
		return text
	}
	if body := check(http.MethodPost, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/refresh", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("SMB refresh offline body=%s", body)
	}
	if body := check(http.MethodPost, "/api/v1/admin/scan", `{"source":"smb","backend_id":`+jsonNumber(backend.ID)+`}`, 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("SMB scan offline body=%s", body)
	}
	if body := check(http.MethodGet, "/api/v1/admin/storage-browse?source=smb&backend_id="+jsonNumber(backend.ID), "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("SMB browse offline body=%s", body)
	}
	if body := check(http.MethodPost, "/launch/"+jsonNumber(g.ID), "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("SMB launch offline body=%s", body)
	}
	if body := check(http.MethodGet, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/check-storage", "", 200); !strings.Contains(body, "无法访问") || !strings.Contains(body, `"ok":false`) {
		t.Fatalf("SMB check-storage offline body=%s", body)
	}
	rt := issueRuntimeCookieForTest(t, env, g)
	for _, asset := range []string{"/", "/js/rpg_core.js"} {
		r := env.request(http.MethodGet, g.Key+".localhost", asset, nil, []*http.Cookie{rt}, nil)
		text := readBody(t, r)
		if r.StatusCode != 503 || !strings.Contains(text, "无法访问") {
			t.Fatalf("SMB runtime offline %s status=%d body=%s", asset, r.StatusCode, text)
		}
	}
}

func TestLocalBackendOfflineShowsFriendlyInaccessible(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()
	root := filepath.Join(t.TempDir(), "local-offline")
	gameDir := filepath.Join(root, "OfflineGame")
	copyTestTree(t, env.gameDir, gameDir)
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "离线本地", "kind": "local", "enabled": true, "root_path": root,
	})
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/games",
		jsonBody(t, map[string]any{"items": []map[string]any{{"path": gameDir, "backend_id": backend.ID}}}), cookie, headers)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("register local backend game status=%d body=%s", res.StatusCode, body)
	}
	var reg struct {
		Added []Game `json:"added"`
	}
	if err := json.Unmarshal([]byte(body), &reg); err != nil || len(reg.Added) != 1 {
		t.Fatalf("register local backend game = %s", body)
	}
	g := reg.Added[0]
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	res = env.request(http.MethodGet, "localhost", "/api/v1/games/"+jsonNumber(g.ID), nil, cookie, nil)
	var detail struct {
		StorageError string `json:"storage_error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&detail)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(detail.StorageError, "无法访问") {
		t.Fatalf("offline local backend detail status=%d err=%q", res.StatusCode, detail.StorageError)
	}
	check := func(method, path, body string, wantStatus int) string {
		t.Helper()
		var raw []byte
		if body != "" {
			raw = []byte(body)
		}
		r := env.request(method, "localhost", path, raw, cookie, headers)
		text := readBody(t, r)
		if r.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, r.StatusCode, wantStatus, text)
		}
		return text
	}
	if body := check(http.MethodPost, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/refresh", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local refresh offline body=%s", body)
	}
	if body := check(http.MethodPost, "/api/v1/admin/scan", `{"source":"local","backend_id":`+jsonNumber(backend.ID)+`}`, 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local scan offline body=%s", body)
	}
	if body := check(http.MethodGet, "/api/v1/admin/storage-browse?source=local&backend_id="+jsonNumber(backend.ID), "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local browse offline body=%s", body)
	}
	if body := check(http.MethodPost, "/launch/"+jsonNumber(g.ID), "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local launch offline body=%s", body)
	}
	if body := check(http.MethodGet, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/download?format=zip", "", 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local download offline body=%s", body)
	}
	if body := check(http.MethodPost, "/api/v1/admin/games/"+jsonNumber(g.ID)+"/pack", `{"compress":"none"}`, 503); !strings.Contains(body, "无法访问") {
		t.Fatalf("local pack offline body=%s", body)
	}
	rt := issueRuntimeCookieForTest(t, env, g)
	for _, asset := range []string{"/", "/js/rpg_core.js"} {
		r := env.request(http.MethodGet, g.Key+".localhost", asset, nil, []*http.Cookie{rt}, nil)
		text := readBody(t, r)
		if r.StatusCode != 503 || !strings.Contains(text, "无法访问") {
			t.Fatalf("local runtime offline %s status=%d body=%s", asset, r.StatusCode, text)
		}
	}
}
