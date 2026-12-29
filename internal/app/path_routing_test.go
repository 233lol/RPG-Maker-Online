package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/config"
	"strings"
	"testing"
)

func TestNormalizeGameRoutingAndPathPrefix(t *testing.T) {
	for in, want := range map[string]string{"": "host", "HOST": "host", "path": "path", " Both ": "both", "weird": "host"} {
		if got := config.NormalizeGameRouting(in); got != want {
			t.Fatalf("config.NormalizeGameRouting(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"":          "/play",
		"play":      "/play",
		"/play/":    "/play",
		"/g/":       "/g",
		"/games/v2": "/games/v2",
		"/":         "/play",
		"/api":      "/play",
		"/launch/x": "/play",
		"/_rmo":     "/play",
		"/bad path": "/play",
	} {
		if got := config.NormalizeGamePathPrefix(in); got != want {
			t.Fatalf("config.NormalizeGamePathPrefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func launchPathRuntime(e *testEnv) (*url.URL, *http.Cookie) {
	e.t.Helper()
	res := e.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(e.game.ID), nil, []*http.Cookie{e.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 303 {
		e.t.Fatalf("launch status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	wantEnter := "/play/" + e.game.Key + "/_rmo/enter"
	if loc.Host != "" || loc.Path != wantEnter || loc.Query().Get("ticket") == "" {
		e.t.Fatalf("unexpected path-mode launch location: %s", loc.String())
	}
	res = e.request(http.MethodGet, "localhost", loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 303 {
		e.t.Fatalf("enter status = %d body=%s", res.StatusCode, readBody(e.t, res))
	}
	location := res.Header.Get("Location")
	if location != "/play/"+e.game.Key+"/" {
		e.t.Fatalf("enter redirect = %q, want game path root", location)
	}
	rt := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if rt == nil {
		e.t.Fatal("no runtime cookie")
	}
	if wantPath := "/play/" + e.game.Key + "/"; rt.Path != wantPath {
		e.t.Fatalf("runtime cookie path = %q, want %q", rt.Path, wantPath)
	}
	// tickets stay single-use
	res = e.request(http.MethodGet, "localhost", loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 403 {
		e.t.Fatalf("reused ticket status = %d, want 403", res.StatusCode)
	}
	res.Body.Close()
	return loc, rt
}

func decodeBootPayload(t *testing.T, body string) map[string]any {
	t.Helper()
	const marker = "window.__RMO_BOOT__="
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("boot payload missing marker: %q", body[:min(len(body), 80)])
	}
	raw := strings.TrimSuffix(strings.TrimSpace(body[i+len(marker):]), ";")
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("boot payload JSON: %v", err)
	}
	return out
}

func TestPathRoutingServesGameUnderPlayPrefix(t *testing.T) {
	env := newTestEnv(t)
	env.app.cfg.GameRouting = "path"
	env.app.cfg.GamePathPrefix = "/play"
	env.setupAndRegister()
	base := "/play/" + env.game.Key
	origin := "http://localhost"

	// In path-only mode the legacy subdomain is not a game origin.
	res := env.request(http.MethodGet, env.game.Key+".localhost", "/", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("X-RMO-Game") != "" {
		t.Fatalf("subdomain request in path mode should hit manager SPA, got %d header=%q", res.StatusCode, res.Header.Get("X-RMO-Game"))
	}

	// Missing trailing slash redirects so relative asset URLs stay prefixed.
	res = env.request(http.MethodGet, "localhost", base+"?x=1", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusPermanentRedirect || res.Header.Get("Location") != base+"/?x=1" {
		t.Fatalf("prefix root redirect = %d %q", res.StatusCode, res.Header.Get("Location"))
	}

	_, rt := launchPathRuntime(env)

	// Index injection and runtime boot payload use the path prefix.
	res = env.request(http.MethodGet, "localhost", base+"/", nil, []*http.Cookie{rt}, nil)
	html := readBody(t, res)
	if res.StatusCode != 200 || res.Header.Get("X-RMO-Game") != env.game.Key {
		t.Fatalf("game index status=%d header=%q", res.StatusCode, res.Header.Get("X-RMO-Game"))
	}
	if !strings.Contains(html, `src="`+base+`/_rmo/boot.js?v=`) || !strings.Contains(html, `src="`+base+`/_rmo/runtime.js?v=`) {
		t.Fatalf("index missing prefixed runtime scripts: %s", html)
	}

	res = env.request(http.MethodGet, "localhost", base+"/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	boot := decodeBootPayload(t, readBody(t, res))
	if boot["base"] != base || boot["apiBase"] != base+"/_rmo/api" {
		t.Fatalf("boot routing fields = base:%v apiBase:%v", boot["base"], boot["apiBase"])
	}
	if boot["managerUrl"] != "http://localhost" {
		t.Fatalf("boot managerUrl = %v, want manager origin", boot["managerUrl"])
	}

	// Runtime save API works below the prefix and validates Origin.
	putURL := base + "/_rmo/api/files/file1.rpgsave"
	res = env.request(http.MethodPut, "localhost", putURL, []byte("path-save"), []*http.Cookie{rt},
		map[string]string{"X-RMO-Base-Version": "0", "Origin": origin})
	if res.StatusCode != 200 {
		t.Fatalf("path-mode save put = %d body=%s", res.StatusCode, readBody(t, res))
	}
	res.Body.Close()
	res = env.request(http.MethodGet, "localhost", base+"/_rmo/api/files/file1.rpgsave", nil, []*http.Cookie{rt}, nil)
	if body := readBody(t, res); res.StatusCode != 200 || body != "path-save" {
		t.Fatalf("path-mode save get = %d %q", res.StatusCode, body)
	}

	// Static assets work with and without the trailing slash; private game
	// paths remain blocked after prefix stripping.
	res = env.request(http.MethodGet, "localhost", base+"/js/rpg_core.js", nil, []*http.Cookie{rt}, nil)
	if body := readBody(t, res); res.StatusCode != 200 || !strings.Contains(body, "RPGMAKER_NAME") {
		t.Fatalf("static asset = %d %q", res.StatusCode, body)
	}
	cssRel := filepath.Join("www", "css")
	if err := os.MkdirAll(filepath.Join(env.gameDir, cssRel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.gameDir, cssRel, "game.css"), []byte(`.bg { background-image: url(/img/bg.png); }`), 0o644); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", base+"/css/game.css", nil, []*http.Cookie{rt}, nil)
	if body := readBody(t, res); res.StatusCode != 200 || !strings.Contains(body, "url("+base+"/img/bg.png?rmo_v=") {
		t.Fatalf("path-mode css rewrite = %d %q", res.StatusCode, body)
	}
	res = env.request(http.MethodGet, "localhost", base+"/save/file9.rpgsave", nil, []*http.Cookie{rt}, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("path-mode save dir status = %d, want 404", res.StatusCode)
	}
	res = env.request(http.MethodGet, "localhost", base+"/_rmo/unknown", nil, []*http.Cookie{rt}, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("unknown _rmo status = %d, want 404", res.StatusCode)
	}

	// All HTML child pages also receive the prefixed runtime script.
	childPath := filepath.Join(env.gameDir, "www", "child.html")
	if err := os.WriteFile(childPath, []byte("<!doctype html><html><head><title>child</title></head><body>ok</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = env.request(http.MethodGet, "localhost", base+"/child.html", nil, []*http.Cookie{rt}, nil)
	childHTML := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(childHTML, `src="`+base+`/_rmo/runtime.js?v=`) {
		t.Fatalf("child page %d missing prefixed runtime script: %s", res.StatusCode, childHTML)
	}

	// Manager API stays on the base host with the same session cookie.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, []*http.Cookie{env.cookie}, nil)
	infoBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(infoBody, `"game_routing":"path"`) || !strings.Contains(infoBody, `"game_path_prefix":"/play"`) {
		t.Fatalf("admin info routing fields status=%d body=%s", res.StatusCode, infoBody)
	}

	// Unknown game keys below the prefix are 404, not manager SPA fallback.
	res = env.request(http.MethodGet, "localhost", "/play/unknown/", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("unknown game path status = %d, want 404", res.StatusCode)
	}
	// The bare prefix without a game key still belongs to the manager SPA.
	res = env.request(http.MethodGet, "localhost", "/play/", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("bare prefix status = %d, want 200", res.StatusCode)
	}
}

func TestPathRoutingWithCustomPrefix(t *testing.T) {
	env := newTestEnv(t)
	env.app.cfg.GameRouting = "path"
	env.app.cfg.GamePathPrefix = "/arcade/v2"
	env.setupAndRegister()
	base := "/arcade/v2/" + env.game.Key

	res := env.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(env.game.ID), nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 303 {
		t.Fatalf("launch status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != base+"/_rmo/enter" || loc.Query().Get("ticket") == "" {
		t.Fatalf("custom-prefix launch location = %s, want %s/_rmo/enter?ticket=...", loc.String(), base)
	}
	res = env.request(http.MethodGet, "localhost", loc.RequestURI(), nil, nil, nil)
	if res.StatusCode != 303 {
		t.Fatalf("enter status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	location := res.Header.Get("Location")
	rt := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if location != base+"/" {
		t.Fatalf("custom-prefix enter redirect = %q, want %q", location, base+"/")
	}
	if rt == nil || rt.Path != base+"/" {
		t.Fatalf("custom-prefix runtime cookie = %+v, want path %q", rt, base+"/")
	}

	res = env.request(http.MethodGet, "localhost", base+"/_rmo/boot.js", nil, []*http.Cookie{rt}, nil)
	boot := decodeBootPayload(t, readBody(t, res))
	if boot["base"] != base || boot["apiBase"] != base+"/_rmo/api" {
		t.Fatalf("custom-prefix boot payload base=%v apiBase=%v", boot["base"], boot["apiBase"])
	}
	res = env.request(http.MethodGet, "localhost", base+"/", nil, []*http.Cookie{rt}, nil)
	html := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(html, `src="`+base+`/_rmo/runtime.js?v=`) || !strings.Contains(html, `src="`+base+`/_rmo/boot.js?v=`) {
		t.Fatalf("custom-prefix index status=%d missing prefixed scripts", res.StatusCode)
	}
	res = env.request(http.MethodGet, "localhost", "/arcade/v2/unknown/", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("unknown game under custom prefix status = %d, want 404", res.StatusCode)
	}
	// Manager API remains on the unprefixed root.
	res = env.request(http.MethodGet, "localhost", "/api/v1/admin/info", nil, []*http.Cookie{env.cookie}, nil)
	infoBody := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(infoBody, `"game_path_prefix":"/arcade/v2"`) {
		t.Fatalf("custom-prefix admin info status=%d body=%s", res.StatusCode, infoBody)
	}
}

func TestBothRoutingKeepsHostAndPathBootSeparate(t *testing.T) {
	env := newTestEnv(t)
	env.app.cfg.GameRouting = "both"
	env.app.cfg.GamePathPrefix = "/play"
	env.setupAndRegister()
	base := "/play/" + env.game.Key
	host := env.game.Key + ".localhost"

	// Launch chooses path routing in "both" mode.
	_, pathCookie := launchPathRuntime(env)
	res := env.request(http.MethodGet, host, "/", nil, nil, nil)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("host game root without host cookie status = %d, want 401", res.StatusCode)
	}

	// Create a host-mode runtime session using a fresh ticket.
	res = env.request(http.MethodPost, "localhost", "/launch/"+jsonNumber(env.game.ID), nil, []*http.Cookie{env.cookie},
		map[string]string{"Origin": "http://localhost"})
	if res.StatusCode != 303 {
		t.Fatalf("second launch status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ticket := loc.Query().Get("ticket")
	res = env.request(http.MethodGet, host, "/_rmo/enter?ticket="+ticket, nil, nil, nil)
	if res.StatusCode != 303 {
		t.Fatalf("host enter status = %d body=%s", res.StatusCode, readBody(t, res))
	}
	hostCookie := findCookie(res.Cookies(), runtimeCookie)
	res.Body.Close()
	if hostCookie == nil || hostCookie.Path != "/" {
		t.Fatalf("host runtime cookie = %+v, want path /", hostCookie)
	}

	// Host boot payload has no path base and root-relative API.
	res = env.request(http.MethodGet, host, "/_rmo/boot.js", nil, []*http.Cookie{hostCookie}, nil)
	hostBoot := decodeBootPayload(t, readBody(t, res))
	if hostBoot["apiBase"] != "/_rmo/api" {
		t.Fatalf("host boot apiBase = %v", hostBoot["apiBase"])
	}
	if _, ok := hostBoot["base"]; ok {
		t.Fatalf("host boot should omit base, got %v", hostBoot["base"])
	}

	// Path boot payload still uses its own prefix (boot cache is keyed by base).
	res = env.request(http.MethodGet, "localhost", base+"/_rmo/boot.js", nil, []*http.Cookie{pathCookie}, nil)
	pathBoot := decodeBootPayload(t, readBody(t, res))
	if pathBoot["base"] != base || pathBoot["apiBase"] != base+"/_rmo/api" {
		t.Fatalf("path boot after host boot = base:%v apiBase:%v", pathBoot["base"], pathBoot["apiBase"])
	}

	// Both request styles serve the game root with the matching injected tags.
	res = env.request(http.MethodGet, host, "/", nil, []*http.Cookie{hostCookie}, nil)
	hostHTML := readBody(t, res)
	if !strings.Contains(hostHTML, `src="/_rmo/runtime.js?v=`) || !strings.Contains(hostHTML, `src="/_rmo/boot.js?v=`) {
		t.Fatalf("host index missing root-relative scripts")
	}
	res = env.request(http.MethodGet, "localhost", base+"/", nil, []*http.Cookie{pathCookie}, nil)
	pathHTML := readBody(t, res)
	if !strings.Contains(pathHTML, `src="`+base+`/_rmo/runtime.js?v=`) {
		t.Fatalf("path index missing prefixed runtime script")
	}
}

func TestPathModeRewritesStaticRootAbsoluteAssets(t *testing.T) {
	base := "/play/key1"
	css := `.bg { background: url(/img/pictures/a.png); }
.foo { background: url("/img/bg.png"); }
.two { background: url("/play/key1/img/c.png"); }`
	gotCSS := rewritePathModeCSS(css, base)
	if strings.Contains(gotCSS, "url(/img/") || strings.Contains(gotCSS, "url(\"/img/") {
		t.Fatalf("css root paths not rewritten: %s", gotCSS)
	}
	if !strings.Contains(gotCSS, "url("+base+"/img/pictures/a.png)") || !strings.Contains(gotCSS, "url(\""+base+"/img/bg.png\")") {
		t.Fatalf("unexpected css rewrite: %s", gotCSS)
	}
	if !strings.Contains(gotCSS, `url("/play/key1/img/c.png")`) {
		t.Fatalf("already-prefixed css path changed: %s", gotCSS)
	}
	html := `<link rel="stylesheet" href="/css/game.css"><script src="/js/plugins.js"></script>` +
		`<img srcset="/img/a.png 1x, /img/b.png 2x"><a href="/manager">home</a>` +
		`<style>.x{background:url('/img/x.png')}</style><script src="/play/key1/js/main.js"></script>`
	gotHTML := rewritePathModeHTML(html, base)
	for _, want := range []string{
		`href="` + base + `/css/game.css"`,
		`src="` + base + `/js/plugins.js"`,
		`srcset="` + base + `/img/a.png 1x, ` + base + `/img/b.png 2x"`,
		`url('` + base + `/img/x.png')`,
		`src="/play/key1/js/main.js"`,
		`href="/manager"`,
	} {
		if !strings.Contains(gotHTML, want) {
			t.Errorf("rewritten html missing %q: %s", want, gotHTML)
		}
	}
	if rewritten := rewritePathModeResource("/api/v1/status", base); rewritten != "/api/v1/status" {
		t.Errorf("api path rewritten: %q", rewritten)
	}
	if got := rewritePathModeResource("/assets/app.js", base); got != base+"/assets/app.js" {
		t.Errorf("game assets path = %q, want rewritten under base", got)
	}
	customBase := "/games/key1"
	if got := rewritePathModeResource("/play/img/a.png", customBase); got != customBase+"/play/img/a.png" {
		t.Errorf("custom prefix /play asset = %q", got)
	}
	if got := rewritePathModeResource("/games/other/x.png", customBase); got != "/games/other/x.png" {
		t.Errorf("custom route prefix path rewritten: %q", got)
	}
}
