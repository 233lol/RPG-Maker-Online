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
		const marker = "window.__RMO_BOOT__="
		i := strings.Index(html, marker)
		if i < 0 {
			t.Fatalf("GET %s missing boot payload", target)
		}
		rest := html[i+len(marker):]
		if j := strings.Index(rest, ";</script>"); j >= 0 {
			rest = rest[:j]
		}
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
			t.Fatalf("GET %s boot JSON: %v", target, err)
		}
		if boot.User.ID == 0 || boot.User.Username == "" {
			t.Fatalf("GET %s used anonymous boot user: %+v", target, boot.User)
		}
		if len(boot.Files) != 1 || boot.Files[0].Name != "file1.rpgsave" || boot.Files[0].Data != wantData {
			t.Fatalf("GET %s boot files = %+v, want file1.rpgsave", target, boot.Files)
		}
	}
}
