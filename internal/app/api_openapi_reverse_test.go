package app

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestOpenAPICoversRouter checks the reverse direction of the OpenAPI route
// validation: route literals and dispatch branch labels in the routing source
// must all be represented in docs/openapi.json, so newly added endpoints cannot
// silently ship undocumented.
func TestOpenAPICoversRouter(t *testing.T) {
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
	templates := make([]string, 0, len(spec.Paths))
	for p := range spec.Paths {
		templates = append(templates, p)
	}
	sort.Strings(templates)

	// 1) Every route-like string literal in non-test app sources must match a
	// documented path template (or be a prefix of one).
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	litChecked := 0
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			if !strings.HasPrefix(val, "/api/v1") && !strings.HasPrefix(val, "/_rmo/api") && !strings.HasPrefix(val, "/launch") {
				return true
			}
			if strings.ContainsAny(val, "%? *") || strings.Contains(val, "://") {
				return true
			}
			// /api/v1/node/ws is served by the dedicated -node-addr listener,
			// not the manager HTTP router.
			if val == nodeHubWSPath {
				return true
			}
			litChecked++
			if !documentedRouteOrPrefix(templates, val) {
				t.Errorf("%s: route literal %q is not represented in docs/openapi.json; update internal/apidoc and regenerate", name, val)
			}
			return true
		})
	}
	if litChecked == 0 {
		t.Fatal("no route literals scanned")
	}

	// 2) Dispatch branch labels in the main routers must map to documented
	// path templates as well.
	readFile := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(b)
	}
	funcBody := func(src, name string) string {
		t.Helper()
		marker := "func (a *App) " + name + "("
		start := strings.Index(src, marker)
		if start < 0 {
			t.Fatalf("function %s not found", name)
		}
		rest := src[start+len(marker):]
		if next := strings.Index(rest, "\nfunc "); next >= 0 {
			return rest[:next]
		}
		return rest
	}
	restEqualRe := regexp.MustCompile(`rest\s*==\s*"([^"]+)"`)
	restPrefixRe := regexp.MustCompile(`strings\.HasPrefix\(rest,\s*"([^"]+)"\)`)
	partsEqualRe := regexp.MustCompile(`parts\[(\d+)\]\s*==\s*"([^"]+)"`)
	caseRe := regexp.MustCompile(`case\s+"([^"]+)"`)

	checkPaths := func(label string, values []string, require func(string) bool) {
		t.Helper()
		for _, v := range values {
			if !require(v) {
				t.Errorf("%s: route branch %q is not represented in docs/openapi.json", label, v)
			}
		}
	}

	adminSrc := readFile("api_admin.go")
	for _, m := range append(restEqualRe.FindAllStringSubmatch(funcBody(adminSrc, "apiAdmin"), -1),
		restPrefixRe.FindAllStringSubmatch(funcBody(adminSrc, "apiAdmin"), -1)...) {
		val := strings.Trim(m[1], "/")
		checkPaths("apiAdmin", []string{val}, func(v string) bool {
			return documentedRouteOrPrefix(templates, "/api/v1/admin/"+v)
		})
	}
	checkPaths("apiAdminGame", literalsOfParts(partsEqualRe, funcBody(adminSrc, "apiAdminGame"), 1), func(v string) bool {
		return documentedRouteOrPrefix(templates, "/api/v1/admin/games/{id}/"+v)
	})
	usersBody := funcBody(adminSrc, "apiAdminUsers")
	for _, m := range restEqualRe.FindAllStringSubmatch(usersBody, -1) {
		checkPaths("apiAdminUsers", []string{m[1]}, func(v string) bool {
			return documentedRouteOrPrefix(templates, "/api/v1/admin/users/"+v)
		})
	}
	checkPaths("apiAdminUsers", literalsOfParts(partsEqualRe, usersBody, 1), func(v string) bool {
		return documentedRouteOrPrefix(templates, "/api/v1/admin/users/{id}/"+v)
	})
	for _, m := range caseRe.FindAllStringSubmatch(usersBody, -1) {
		checkPaths("apiAdminUsers", []string{m[1]}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/admin/users/{id}/games/{gid}", v)
		})
	}

	apiSrc := readFile("api.go")
	for _, m := range caseRe.FindAllStringSubmatch(funcBody(apiSrc, "apiGame"), -1) {
		checkPaths("apiGame", []string{m[1]}, func(v string) bool {
			return documentedRouteOrPrefix(templates, "/api/v1/games/{id}/"+v)
		})
	}

	savesSrc := readFile("api_saves.go")
	for _, m := range partsEqualRe.FindAllStringSubmatch(funcBody(savesSrc, "handleSaves"), -1) {
		checkPaths("handleSaves", []string{m[2]}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/games/{id}/saves", v)
		})
	}
	snapSrc := readFile("snapshots_api.go")
	for _, m := range partsEqualRe.FindAllStringSubmatch(funcBody(snapSrc, "handleSnapshots"), -1) {
		checkPaths("handleSnapshots", []string{m[2]}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/games/{id}/snapshots", v)
		})
	}
	for _, m := range caseRe.FindAllStringSubmatch(funcBody(snapSrc, "handleSnapshots"), -1) {
		checkPaths("handleSnapshots", []string{m[1]}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/games/{id}/snapshots", v)
		})
	}
	storageHistSrc := readFile("storage_history_api.go")
	storageBody := funcBody(storageHistSrc, "handleGameStorage")
	for _, m := range append(caseRe.FindAllStringSubmatch(storageBody, -1), partsEqualRe.FindAllStringSubmatch(storageBody, -1)...) {
		val := m[len(m)-1]
		checkPaths("handleGameStorage", []string{val}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/games/{id}/storage", v)
		})
	}
	runtimeSrc := readFile("runtime.go")
	runtimeBody := funcBody(runtimeSrc, "handleRuntimeAPI")
	for _, m := range append(restEqualRe.FindAllStringSubmatch(runtimeBody, -1), restPrefixRe.FindAllStringSubmatch(runtimeBody, -1)...) {
		checkPaths("handleRuntimeAPI", []string{m[1]}, func(v string) bool {
			return documentedRouteOrPrefix(templates, "/_rmo/api/"+strings.Trim(v, "/"))
		})
	}

	adminUserSrc := readFile("admin_user_saves.go")
	for _, m := range partsEqualRe.FindAllStringSubmatch(funcBody(adminUserSrc, "handleAdminUserSaves"), -1) {
		checkPaths("handleAdminUserSaves", []string{m[2]}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/admin/users/{id}/games/{gid}/saves", v)
		})
	}
	adminSnapBody := funcBody(adminUserSrc, "handleAdminUserSnapshots")
	for _, m := range append(caseRe.FindAllStringSubmatch(adminSnapBody, -1), partsEqualRe.FindAllStringSubmatch(adminSnapBody, -1)...) {
		val := m[len(m)-1]
		checkPaths("handleAdminUserSnapshots", []string{val}, func(v string) bool {
			return documentedPathHasSegment(templates, "/api/v1/admin/users/{id}/games/{gid}/snapshots", v)
		})
	}

	// Also make sure the reverse assertions above actually tested something.
	if len(partsEqualRe.FindAllStringSubmatch(funcBody(adminSrc, "apiAdminGame"), -1)) == 0 {
		t.Fatal("apiAdminGame route extraction returned no items")
	}
}

func literalsOfParts(re *regexp.Regexp, body string, index int) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		idx, err := strconv.Atoi(m[1])
		if err != nil || idx != index || seen[m[2]] {
			continue
		}
		seen[m[2]] = true
		out = append(out, m[2])
	}
	return out
}

func documentedRouteOrPrefix(templates []string, candidate string) bool {
	candidate = strings.TrimRight(candidate, "/")
	if candidate == "" {
		return false
	}
	for _, tmpl := range templates {
		if pathTemplateMatches(tmpl, candidate) {
			return true
		}
		if strings.HasPrefix(tmpl, candidate+"/") {
			return true
		}
	}
	return false
}

func documentedPathHasSegment(templates []string, prefix, segment string) bool {
	for _, tmpl := range templates {
		if tmpl != prefix && !strings.HasPrefix(tmpl, prefix+"/") {
			continue
		}
		for _, part := range strings.Split(tmpl, "/") {
			if part == segment {
				return true
			}
		}
	}
	return false
}

func pathTemplateMatches(tmpl, concrete string) bool {
	ts := strings.Split(strings.Trim(tmpl, "/"), "/")
	cs := strings.Split(strings.Trim(concrete, "/"), "/")
	if len(ts) != len(cs) {
		return false
	}
	for i := range ts {
		if strings.HasPrefix(ts[i], "{") && strings.HasSuffix(ts[i], "}") {
			if cs[i] == "" {
				return false
			}
			continue
		}
		if ts[i] != cs[i] {
			return false
		}
	}
	return true
}
