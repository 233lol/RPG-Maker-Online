package apidoc

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestGeneratedDocsUpToDate(t *testing.T) {
	spec, err := BuildOpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	markdown := []byte(BuildMarkdown())
	for _, tc := range []struct {
		path string
		want []byte
	}{
		{"../../docs/openapi.json", spec},
		{"../../docs/api.md", markdown},
	} {
		got, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("read %s: %v", tc.path, err)
		}
		if !bytes.Equal(got, tc.want) {
			if os.Getenv("RMO_UPDATE_DOCS") == "1" {
				if err := os.WriteFile(tc.path, tc.want, 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			t.Fatalf("%s is out of date; run `go run ./scripts/gen-openapi` (or RMO_UPDATE_DOCS=1 go test ./internal/apidoc)", tc.path)
		}
	}
}

func TestOpenAPIStructure(t *testing.T) {
	spec, err := BuildOpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OpenAPI    string                               `json:"openapi"`
		Info       map[string]any                       `json:"info"`
		Paths      map[string]map[string]map[string]any `json:"paths"`
		Components map[string]any                       `json:"components"`
	}
	if err := json.Unmarshal(spec, &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.0.") {
		t.Fatalf("openapi version = %q", doc.OpenAPI)
	}
	if doc.Info["title"] == "" || doc.Info["version"] == "" {
		t.Fatalf("missing info fields: %+v", doc.Info)
	}
	ops := 0
	seenIDs := map[string]string{}
	validMethods := map[string]bool{"get": true, "put": true, "post": true, "delete": true, "patch": true, "head": true, "options": true}
	for path, methods := range doc.Paths {
		for method, obj := range methods {
			if !validMethods[method] {
				t.Fatalf("unexpected key %q under path %q", method, path)
			}
			ops++
			id, _ := obj["operationId"].(string)
			if id == "" {
				t.Fatalf("%s %s missing operationId", method, path)
			}
			if prev, dup := seenIDs[id]; dup {
				t.Fatalf("duplicate operationId %q for %s %s and %s", id, method, path, prev)
			}
			seenIDs[id] = method + " " + path
			responses, ok := obj["responses"].(map[string]any)
			if !ok {
				t.Fatalf("%s %s missing responses", method, path)
			}
			if _, ok := responses["200"]; !ok {
				t.Fatalf("%s %s missing 200 response", method, path)
			}
			if _, ok := responses["default"]; !ok {
				t.Fatalf("%s %s missing default error response", method, path)
			}
			var expectedParams []string
			for _, part := range strings.Split(path, "/") {
				if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
					expectedParams = append(expectedParams, strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}"))
				}
			}
			rawParams, _ := obj["parameters"].([]any)
			if len(rawParams) != len(expectedParams) {
				t.Fatalf("%s %s has %d parameters, want %d", method, path, len(rawParams), len(expectedParams))
			}
			for i, param := range rawParams {
				pm := param.(map[string]any)
				if pm["name"] != expectedParams[i] || pm["in"] != "path" || pm["required"] != true {
					t.Fatalf("%s %s parameter %d = %#v", method, path, i, pm)
				}
			}
			if path == "" || !strings.HasPrefix(path, "/") {
				t.Fatalf("invalid path %q", path)
			}
		}
	}
	if ops != len(Operations) || ops == 0 {
		t.Fatalf("documented operations = %d, catalog = %d", ops, len(Operations))
	}
	seenPair := map[string]bool{}
	for _, o := range Operations {
		key := o.Method + " " + o.Path
		if seenPair[key] {
			t.Fatalf("duplicate catalog operation %s", key)
		}
		seenPair[key] = true
		if o.Security != SecPublic && o.Security != SecSession && o.Security != SecRuntime {
			t.Fatalf("invalid security %q on %s", o.Security, key)
		}
		if o.Admin && o.Security != SecSession {
			t.Fatalf("admin operation %s must use session security", key)
		}
		if strings.TrimSpace(o.Summary) == "" || strings.TrimSpace(o.Tag) == "" {
			t.Fatalf("operation %s missing summary/tag", key)
		}
	}
	if _, ok := doc.Components["securitySchemes"]; !ok {
		t.Fatalf("missing securitySchemes")
	}
}
