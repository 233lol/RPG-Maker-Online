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

func TestGameServiceWorkerEndpointAndBootVersion(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	host := env.game.Key + ".localhost"

	// The service worker script is served with root scope permission and cache headers.
	res := env.request(http.MethodGet, host, "/_rmo/sw.js?u=123&v=abc", nil, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("sw status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if got := res.Header.Get("Service-Worker-Allowed"); got != "/" {
		t.Fatalf("Service-Worker-Allowed = %q", got)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("sw content-type = %q", ct)
	}
	body := readBody(t, res)
	for _, want := range []string{
		"rmo-clear-assets", "MAX_CACHE_ENTRIES", "MAX_CACHE_ENTRY_BYTES", "TRIM_EVERY_PUTS",
		"openAssetCache", "caches.open", "cache.match", "isCacheable", `endsWith(".json")`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("service worker missing %q", want)
		}
	}

	// The parallel worker bundle is served from the game origin for real Web Workers.
	res = env.request(http.MethodGet, host, "/_rmo/worker.js", nil, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("worker status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("worker content-type = %q", ct)
	}
	workerBody := readBody(t, res)
	if !strings.Contains(workerBody, "rmo-worker-init") || !strings.Contains(workerBody, "parentPort") {
		t.Fatalf("worker bundle missing protocol markers")
	}

	// Boot payload exposes the game update timestamp used to version caches.
	loc, rt := env.launchRuntime()
	_ = loc
	u, _ := url.Parse("http://" + host + "/_rmo/boot.js")
	req := env.request(http.MethodGet, host, u.RequestURI(), nil, []*http.Cookie{rt}, nil)
	if req.StatusCode != 200 {
		t.Fatalf("boot status=%d", req.StatusCode)
	}
	boot := readBody(t, req)
	if !strings.Contains(boot, `"gameUpdatedAt":`) {
		t.Fatalf("boot payload missing gameUpdatedAt: %s", boot[:min(len(boot), 200)])
	}
}

func TestStaticNodeRequireCompatScan(t *testing.T) {
	env := newTestEnv(t)
	pluginDir := filepath.Join(env.gameDir, "www", "js", "plugins")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plugin := `// compatibility probe
const fs = require('fs');
const fsp = require('node:fs/promises');
const cp = require('child_process');
const gw = require('greenworks');
const rel = require('./local');
const dyn = require("./local2");
`
	if err := os.WriteFile(filepath.Join(pluginDir, "Probe.js"), []byte(plugin), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "Second.js"), []byte("require('fs'); require('child_process');"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.setupAndRegister()

	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/compat", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("compat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		MissingModules []CompatMissingModule `json:"missing_modules"`
		StaticRequires []StaticRequire       `json:"static_requires"`
		Profile        CompatProfile         `json:"profile"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	byModule := map[string]StaticRequire{}
	for _, r := range out.StaticRequires {
		byModule[r.Module] = r
	}
	if _, ok := byModule["./local"]; ok {
		t.Fatalf("relative require should be ignored: %+v", out.StaticRequires)
	}
	for mod, wantSupport := range map[string]string{
		"fs":            "full",
		"fs/promises":   "full",
		"child_process": "partial",
		"greenworks":    "unknown",
	} {
		r, ok := byModule[mod]
		if !ok {
			t.Fatalf("missing static require %q: %+v", mod, out.StaticRequires)
		}
		if r.Support != wantSupport {
			t.Fatalf("%s support = %q, want %q", mod, r.Support, wantSupport)
		}
	}
	if byModule["fs"].Count != 2 || len(byModule["fs"].Files) != 2 {
		t.Fatalf("fs aggregation = %+v", byModule["fs"])
	}
	if byModule["child_process"].Count != 2 {
		t.Fatalf("child_process aggregation = %+v", byModule["child_process"])
	}
	if out.Profile.Level != "partial" || len(out.Profile.PartialModules) != 1 || len(out.Profile.ExternalModules) != 1 {
		t.Fatalf("compat profile = %+v", out.Profile)
	}
	if out.Profile.ExternalModules[0] != "greenworks" {
		t.Fatalf("external modules = %+v", out.Profile.ExternalModules)
	}
	foundRec := map[string]bool{}
	for _, code := range out.Profile.Recommendations {
		foundRec[code] = true
	}
	if !foundRec["partial_shims"] || !foundRec["external_modules"] {
		t.Fatalf("recommendations = %+v", out.Profile.Recommendations)
	}
	// Partial/unknown entries should sort before fully supported ones.
	if out.StaticRequires[0].Module == "fs" {
		t.Fatalf("expected non-full modules first: %+v", out.StaticRequires)
	}
}

func TestStaticNodeRequireClassifiesPunycodeAndNWModules(t *testing.T) {
	for _, tc := range []struct {
		input       string
		wantModule  string
		wantSupport string
	}{
		{"punycode", "punycode", "full"},
		{"node:punycode", "punycode", "full"},
		{"nw.gui", "nw.gui", "full"},
		{"nw", "nw", "full"},
		{"original-fs", "original-fs", "full"},
		{"_process", "_process", "full"},
		{"timers/promises", "timers/promises", "full"},
		{"worker_threads", "worker_threads", "partial"},
	} {
		mod, support, ok := classifyStaticNodeRequire(tc.input)
		if !ok || mod != tc.wantModule || support != tc.wantSupport {
			t.Fatalf("classify(%q) = %q,%q,%v; want %q,%q,true", tc.input, mod, support, ok, tc.wantModule, tc.wantSupport)
		}
	}
}

func TestStaticCompatScanRecursiveESMAndDynamicImport(t *testing.T) {
	env := newTestEnv(t)
	nested := filepath.Join(env.gameDir, "www", "js", "plugins", "sub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "import fs from 'node:fs';\nexport { x } from \"./local-esm.js\";\nconst cp = import('child_process');\nimport 'net';\n"
	if err := os.WriteFile(filepath.Join(nested, "Nested.js"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// node_modules should be skipped to avoid noise from bundled libraries.
	nm := filepath.Join(env.gameDir, "www", "js", "node_modules", "lib")
	if err := os.MkdirAll(nm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, "index.js"), []byte("require('greenworks');"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.gameDir, "www", "js", "root.js"), []byte("const p = require('path');"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.setupAndRegister()
	res := env.request(http.MethodGet, "localhost", "/api/v1/admin/games/"+jsonNumber(env.game.ID)+"/compat", nil, []*http.Cookie{env.cookie}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("compat status=%d body=%s", res.StatusCode, readBody(t, res))
	}
	var out struct {
		StaticRequires []StaticRequire `json:"static_requires"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	res.Body.Close()
	byMod := map[string]StaticRequire{}
	for _, r := range out.StaticRequires {
		byMod[r.Module] = r
	}
	if _, ok := byMod["greenworks"]; ok {
		t.Fatalf("node_modules should be skipped: %+v", out.StaticRequires)
	}
	for mod, want := range map[string]string{"fs": "full", "child_process": "partial", "net": "full", "path": "full"} {
		r, ok := byMod[mod]
		if !ok || r.Support != want {
			t.Fatalf("module %s = %+v, want support %s; all=%+v", mod, r, want, out.StaticRequires)
		}
	}
	if byMod["fs"].Files[0] != "js/plugins/sub/Nested.js" {
		t.Fatalf("nested file path = %+v", byMod["fs"].Files)
	}
}

func TestCompatSummaryParsesPartialSuffix(t *testing.T) {
	dir := testTempDir(t)
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := st.CreateFirstAdmin("admin", "hash")
	g, _ := st.CreateGame(Game{Key: "g1", Name: "Game", Engine: "mv", RootPath: "/tmp/g1", WebRoot: "/tmp/g1/www"})
	st.AddEvent(g.ID, &u.ID, "warn", "不支持的 Node 模块：child_process（仅提供兼容占位实现）")
	st.AddEvent(g.ID, &u.ID, "warn", "不支持的 Node 模块：`vm`（已使用空实现兜底）")
	mods, err := st.CompatSummary(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, m := range mods {
		found[m.Module] = true
	}
	if !found["child_process"] || !found["vm"] || len(mods) != 2 {
		t.Fatalf("compat summary = %+v", mods)
	}
}
