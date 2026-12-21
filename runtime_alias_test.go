package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Index aliases such as /./index.html or //index.html must be served with the
// authenticated runtime user's boot snapshot, not an empty anonymous user.
func TestIndexAliasesUseRuntimeUser(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	_, rt := env.launchRuntime()
	host := env.game.Key + ".localhost"
	gameOrigin := "http://" + host

	res := env.request(http.MethodPut, host, "/_rmo/api/files/file1.rpgsave", []byte("cloud-save-data"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": gameOrigin})
	if res.StatusCode != 200 {
		t.Fatalf("put status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()

	wantData := base64.StdEncoding.EncodeToString([]byte("cloud-save-data"))
	for _, target := range []string{"/./index.html", "//index.html"} {
		res := env.request(http.MethodGet, host, target, nil, []*http.Cookie{rt}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("GET %s status = %d", target, res.StatusCode)
		}
		html := readBody(t, res)
		if !strings.Contains(html, `src="/_rmo/boot.js?v=`) || !strings.Contains(html, `src="/_rmo/runtime.js?v=`) {
			t.Fatalf("GET %s missing runtime script tags", target)
		}
	}

	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("boot.js status = %d", res.StatusCode)
	}
	body := readBody(t, res)
	const marker = "window.__RMO_BOOT__="
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatal("boot.js missing payload")
	}
	rest := strings.TrimSuffix(strings.TrimSpace(body[i+len(marker):]), ";")
	var boot struct {
		User struct {
			ID       int64  `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Files []struct {
			Name string `json:"name"`
			Data string `json:"data"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(rest), &boot); err != nil {
		t.Fatalf("boot payload JSON: %v", err)
	}
	if boot.User.ID == 0 || boot.User.Username == "" {
		t.Fatalf("boot.js used anonymous boot user: %+v", boot.User)
	}
	if len(boot.Files) != 1 || boot.Files[0].Name != "file1.rpgsave" || boot.Files[0].Data != wantData {
		t.Fatalf("boot files = %+v, want file1.rpgsave", boot.Files)
	}
}
