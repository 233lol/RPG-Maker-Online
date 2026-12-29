package app

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestOpenAPIDocumentedRoutesMatchRouter validates every operation in the
// generated OpenAPI document against the live router. Each probe sends a
// method/path combination with the required auth so dispatch reaches the
// handler; generic router "not found" or "method not allowed" responses fail.
func TestOpenAPIDocumentedRoutesMatchRouter(t *testing.T) {
	raw, err := os.ReadFile("../../docs/openapi.json")
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse docs/openapi.json: %v", err)
	}

	env := newTestEnv(t)
	env.setupAndRegister()
	_, rtCookie := env.launchRuntime()
	gameHost := env.game.Key + ".localhost"

	// A disposable manager session for probing POST /api/v1/logout without
	// invalidating the shared admin cookie.
	loginRes := env.request(http.MethodPost, "localhost", "/api/v1/login",
		jsonBody(t, map[string]string{"username": "admin", "password": "password123"}), nil,
		map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"})
	if loginRes.StatusCode != 200 {
		t.Fatalf("login probe setup status = %d body=%s", loginRes.StatusCode, readBody(t, loginRes))
	}
	logoutCookie := findCookie(loginRes.Cookies(), sessionCookie)
	loginRes.Body.Close()
	if logoutCookie == nil {
		t.Fatal("login probe setup did not return a session cookie")
	}

	methods := map[string]bool{"get": true, "put": true, "post": true, "delete": true, "patch": true, "head": true, "options": true}
	paths := make([]string, 0, len(spec.Paths))
	for p := range spec.Paths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	checked := 0
	for _, tmpl := range paths {
		ms := spec.Paths[tmpl]
		names := make([]string, 0, len(ms))
		for m := range ms {
			names = append(names, m)
		}
		sort.Strings(names)
		for _, m := range names {
			if !methods[m] {
				continue
			}
			method := strings.ToUpper(m)
			target := openAPIProbePath(tmpl, method, env.game.ID)
			isRuntime := strings.HasPrefix(tmpl, "/_rmo/")
			host := "localhost"
			origin := "http://localhost"
			cookies := []*http.Cookie{env.cookie}
			if isRuntime {
				host = gameHost
				origin = "http://" + gameHost
				cookies = []*http.Cookie{rtCookie}
			} else if tmpl == "/api/v1/logout" {
				cookies = []*http.Cookie{logoutCookie}
			}
			var body []byte
			headers := map[string]string{"Origin": origin, "Accept-Language": "zh"}
			if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch {
				// Invalid JSON deliberately fails early validation so probing
				// write endpoints does not mutate durable state.
				body = []byte("{")
				headers["Content-Type"] = "application/json"
			}
			res := env.request(method, host, target, body, cookies, headers)
			respBody, _ := io.ReadAll(res.Body)
			res.Body.Close()
			checked++

			var errBody struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			_ = json.Unmarshal(respBody, &errBody)
			if res.StatusCode == http.StatusMethodNotAllowed {
				t.Errorf("%s %s -> 405 %s (documented method not accepted at %s)", method, tmpl, strings.TrimSpace(string(respBody)), target)
				continue
			}
			if res.StatusCode == http.StatusNotFound && (errBody.Error == "not found" || errBody.Error == "接口不存在") {
				t.Errorf("%s %s -> router fallback 404 %s (probe %s)", method, tmpl, strings.TrimSpace(string(respBody)), target)
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only checked %d operations; OpenAPI document looks incomplete", checked)
	}
}

func openAPIProbePath(tmpl, method string, gameID int64) string {
	p := tmpl
	game := strconv.FormatInt(gameID, 10)
	p = strings.ReplaceAll(p, "{gid}", game)
	p = strings.ReplaceAll(p, "{version}", "1")
	p = strings.ReplaceAll(p, "{jobId}", "missing")
	p = strings.ReplaceAll(p, "{name}", "file1.rpgsave")
	p = strings.ReplaceAll(p, "{historyId}", "999999")
	p = strings.ReplaceAll(p, "{imageId}", "999999")
	p = strings.ReplaceAll(p, "{sourceId}", "999999")
	p = strings.ReplaceAll(p, "{versionId}", "999999")
	p = strings.ReplaceAll(p, "{backupId}", "999999")
	p = strings.ReplaceAll(p, "{sid}", "999999")
	if !strings.Contains(p, "{id}") {
		return p
	}
	val := "999999"
	switch {
	case tmpl == "/launch/{id}":
		val = "999999"
	case strings.HasPrefix(tmpl, "/api/v1/users/"):
		val = "1"
	case strings.HasPrefix(tmpl, "/api/v1/admin/users/"):
		if method == http.MethodDelete && tmpl == "/api/v1/admin/users/{id}" {
			val = "999999"
		} else {
			val = "1"
		}
	case strings.HasPrefix(tmpl, "/api/v1/me/tokens/"):
		val = "999999"
	case strings.HasPrefix(tmpl, "/api/v1/me/sessions/"):
		val = "missing-session"
	case strings.HasPrefix(tmpl, "/api/v1/admin/tasks/"):
		val = "missing"
	case strings.HasPrefix(tmpl, "/api/v1/admin/groups/"),
		strings.HasPrefix(tmpl, "/api/v1/admin/announcements/"),
		strings.HasPrefix(tmpl, "/api/v1/admin/storage-backends/"),
		strings.HasPrefix(tmpl, "/api/v1/collections/"):
		val = "999999"
	case strings.HasPrefix(tmpl, "/api/v1/admin/games/upload/sessions/"):
		val = "missing-upload"
	case tmpl == "/api/v1/games/{id}" && method == http.MethodDelete:
		val = "999999"
	case tmpl == "/api/v1/admin/games/{id}" && method == http.MethodDelete:
		val = "999999"
	case tmpl == "/api/v1/admin/games/{id}/import-local-saves":
		val = "999999"
	case strings.HasPrefix(tmpl, "/api/v1/games/"), strings.HasPrefix(tmpl, "/api/v1/admin/games/"):
		val = game
	default:
		val = "999999"
	}
	return strings.ReplaceAll(p, "{id}", val)
}
