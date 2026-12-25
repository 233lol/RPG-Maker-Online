package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func urlQueryEscape(s string) string { return url.QueryEscape(s) }

func decodeBrowse(t *testing.T, env *testEnv, query string) (StorageBrowseResult, int, string) {
	t.Helper()
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/storage-browse?"+query, nil, []*http.Cookie{env.cookie}, nil)
	body := readBody(t, res)
	var wrap struct {
		Browse StorageBrowseResult `json:"browse"`
	}
	if res.StatusCode == 200 {
		if err := json.Unmarshal([]byte(body), &wrap); err != nil {
			t.Fatalf("decode browse: %v body=%s", err, body)
		}
	}
	return wrap.Browse, res.StatusCode, body
}

func TestStorageBrowseLocalAndLocalBackend(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	cookie := []*http.Cookie{env.cookie}
	headers := jsonHeaders()

	root := filepath.Join(testTempDir(t), "browse-root")
	if err := os.MkdirAll(filepath.Join(root, "alpha", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha.txt"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Without a backend, configured library roots are offered as starting points.
	env.app.cfg.LibraryRoots = []string{root}
	browse, status, body := decodeBrowse(t, env, "source=local&path=")
	if status != 200 || browse.Source != "local" || len(browse.Entries) != 0 || len(browse.Roots) == 0 {
		t.Fatalf("local roots browse status=%d result=%+v body=%s", status, browse, body)
	}
	foundRoot := false
	for _, r := range browse.Roots {
		if strings.EqualFold(r.Path, root) {
			foundRoot = true
		}
	}
	if !foundRoot {
		t.Fatalf("library root missing from browse roots: %+v", browse.Roots)
	}
	browse, status, body = decodeBrowse(t, env, "source=local&path="+urlQueryEscape(root))
	if status != 200 || browse.Path != root || len(browse.Entries) != 2 ||
		browse.Entries[0].Name != "alpha" || browse.Entries[1].Name != "beta" || !browse.Entries[0].IsDir {
		t.Fatalf("local path browse status=%d result=%+v body=%s", status, browse, body)
	}
	browse, status, body = decodeBrowse(t, env, "source=local&path="+urlQueryEscape(filepath.Join(root, "alpha")))
	if status != 200 || browse.Parent != root || len(browse.Entries) != 1 || browse.Entries[0].Name != "nested" {
		t.Fatalf("local nested browse status=%d result=%+v body=%s", status, browse, body)
	}

	// Local backend browsing is confined to its root.
	backend := createBackendViaAPI(t, env, map[string]any{
		"name": "本地浏览后端", "kind": "local", "enabled": true, "root_path": root,
	})
	browse, status, body = decodeBrowse(t, env, "source=local&backend_id="+jsonNumber(backend.ID))
	if status != 200 || browse.Path != root || len(browse.Entries) != 2 || browse.Parent != "" {
		t.Fatalf("local backend root browse status=%d result=%+v body=%s", status, browse, body)
	}
	browse, status, body = decodeBrowse(t, env, "source=local&backend_id="+jsonNumber(backend.ID)+"&path="+urlQueryEscape(filepath.Join(root, "alpha")))
	if status != 200 || browse.Parent != root || len(browse.Entries) != 1 {
		t.Fatalf("local backend child browse status=%d result=%+v body=%s", status, browse, body)
	}
	_, status, body = decodeBrowse(t, env, "source=local&backend_id="+jsonNumber(backend.ID)+"&path="+urlQueryEscape(testTempDir(t)))
	if status != 400 || !strings.Contains(body, "目录必须位于") {
		t.Fatalf("outside local backend status=%d body=%s", status, body)
	}

	// A missing backend root is reported as an inaccessible source, not a crash.
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	_, status, body = decodeBrowse(t, env, "source=local&backend_id="+jsonNumber(backend.ID))
	if status != 503 || !strings.Contains(body, "无法访问") {
		t.Fatalf("offline local backend browse status=%d body=%s", status, body)
	}

	// Invalid source and missing backend.
	_, status, _ = decodeBrowse(t, env, "source=bogus")
	if status != 400 {
		t.Fatalf("invalid source browse status=%d", status)
	}
	_, status, _ = decodeBrowse(t, env, "source=smb&backend_id=99999")
	if status != 404 {
		t.Fatalf("missing SMB backend browse status=%d", status)
	}
	res := env.request(http.MethodPost, "localhost", "/api/v1/admin/storage-backends",
		jsonBody(t, map[string]any{
			"name": "离线 SMB", "kind": "smb", "enabled": true,
			"host": "127.0.0.1", "port": 1, "share": "games", "username": "u", "password": "p",
		}), cookie, headers)
	offBody := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("create offline SMB status=%d body=%s", res.StatusCode, offBody)
	}
	offSMB := decodeBackendResponse(t, []byte(offBody))
	_, status, body = decodeBrowse(t, env, "source=smb&backend_id="+jsonNumber(offSMB.ID))
	if status != 503 || !strings.Contains(body, "无法访问") {
		t.Fatalf("offline SMB browse status=%d body=%s", status, body)
	}
}

func TestStorageBrowseS3Backend(t *testing.T) {
	env := newTestEnv(t)
	fake, srv := newFakeS3(t, "browse-bucket")
	attachTestS3(t, env, srv, "browse-bucket", "rmo/games")
	env.setupAndRegister()
	fake.put("rmo/games/foo/index.html", []byte("x"))
	fake.put("rmo/games/foo/sub/a.txt", []byte("a"))
	fake.put("rmo/games/bar/package.json", []byte("{}"))
	fake.put("rmo/games/rootfile.txt", []byte("file"))
	fake.put("elsewhere/secret/a.txt", []byte("a"))

	browse, status, body := decodeBrowse(t, env, "source=s3")
	if status != 200 || browse.Path != "rmo/games" || len(browse.Entries) != 2 ||
		browse.Entries[0].Path != "rmo/games/bar" || browse.Entries[1].Path != "rmo/games/foo" {
		t.Fatalf("s3 root browse status=%d result=%+v body=%s", status, browse, body)
	}
	browse, status, body = decodeBrowse(t, env, "source=s3&path=rmo/games/foo")
	if status != 200 || browse.Parent != "rmo/games" || len(browse.Entries) != 1 || browse.Entries[0].Path != "rmo/games/foo/sub" {
		t.Fatalf("s3 child browse status=%d result=%+v body=%s", status, browse, body)
	}
	browse, status, body = decodeBrowse(t, env, "source=s3&path=rmo/games/foo/sub")
	if status != 200 || browse.Parent != "rmo/games/foo" || len(browse.Entries) != 0 {
		t.Fatalf("s3 leaf browse status=%d result=%+v body=%s", status, browse, body)
	}
	_, status, body = decodeBrowse(t, env, "source=s3&path=elsewhere")
	if status != 400 || !strings.Contains(body, "前缀范围") {
		t.Fatalf("s3 outside prefix status=%d body=%s", status, body)
	}
	// S3 failure is reported as an inaccessible source.
	fake.setFailAll(true)
	_, status, body = decodeBrowse(t, env, "source=s3")
	if status != 503 || !strings.Contains(body, "无法访问") {
		t.Fatalf("s3 offline browse status=%d body=%s", status, body)
	}
}
