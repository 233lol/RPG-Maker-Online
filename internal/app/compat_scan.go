package app

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"
)

// StaticRequire summarizes one bare module dependency found while statically
// scanning game plugin scripts.
type StaticRequire struct {
	Module  string   `json:"module"`
	Count   int      `json:"count"`
	Support string   `json:"support"` // full | partial | unsupported | unknown
	Files   []string `json:"files,omitempty"`
}

var staticDependencyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\brequire\s*\(\s*['"]([^'"]+)['"]\s*\)`),
	regexp.MustCompile(`\bimport\s*\(\s*['"]([^'"]+)['"]\s*\)`),
	regexp.MustCompile(`\bfrom\s*['"]([^'"]+)['"]`),
	regexp.MustCompile(`(?:^|[;\n])\s*import\s*['"]([^'"]+)['"]`),
}

// runtimeNodeSupport mirrors the Node built-in modules exposed by the embedded
// runtime (web/runtime/src/nw.ts). "partial" entries are compatibility shims
// with limited or placeholder behavior; anything else browser code cannot run.
var runtimeNodeSupport = map[string]string{
	"assert":              "full",
	"assert/strict":       "full",
	"async_hooks":         "full",
	"buffer":              "full",
	"constants":           "full",
	"crypto":              "full",
	"diagnostics_channel": "full",
	"dns":                 "full",
	"dns/promises":        "full",
	"events":              "full",
	"fs":                  "full",
	"fs/promises":         "full",
	"http":                "full",
	"https":               "full",
	"module":              "full",
	"net":                 "full",
	"os":                  "full",
	"path":                "full",
	"path/posix":          "full",
	"path/win32":          "full",
	"perf_hooks":          "full",
	"process":             "full",
	"punycode":            "full",
	"querystring":         "full",
	"readline":            "full",
	"stream":              "full",
	"stream/consumers":    "full",
	"stream/promises":     "full",
	"stream/web":          "full",
	"string_decoder":      "full",
	"timers":              "full",
	"timers/promises":     "full",
	"tls":                 "full",
	"tty":                 "full",
	"url":                 "full",
	"util":                "full",
	"util/types":          "full",
	"v8":                  "full",
	"vm":                  "full",
	"zlib":                "full",
	"child_process":       "partial",
	"cluster":             "partial",
	"dgram":               "partial",
	"http2":               "partial",
	"inspector":           "partial",
	"repl":                "partial",
	"wasi":                "partial",
	"worker_threads":      "partial",
	// NW.js compatibility modules already provided by the browser runtime.
	"nw":          "full",
	"nw.gui":      "full",
	"original-fs": "full",
	"_process":    "full",
}

var nodeBuiltinNames = map[string]bool{
	"assert": true, "async_hooks": true, "buffer": true, "child_process": true, "cluster": true,
	"console": true, "constants": true, "crypto": true, "dgram": true, "diagnostics_channel": true,
	"dns": true, "domain": true, "events": true, "fs": true, "http": true, "http2": true,
	"https": true, "inspector": true, "module": true, "net": true, "os": true, "path": true,
	"perf_hooks": true, "process": true, "punycode": true, "querystring": true, "readline": true,
	"repl": true, "stream": true, "string_decoder": true, "sys": true, "timers": true,
	"tls": true, "trace_events": true, "tty": true, "url": true, "util": true, "v8": true,
	"vm": true, "wasi": true, "worker_threads": true, "zlib": true,
}

func classifyStaticNodeRequire(name string) (module, support string, ok bool) {
	mod := strings.TrimSpace(name)
	if mod == "" || strings.HasPrefix(mod, ".") || strings.HasPrefix(mod, "/") || strings.HasPrefix(mod, "#") {
		return "", "", false
	}
	if strings.Contains(mod, "://") {
		return "", "", false
	}
	hadNodePrefix := strings.HasPrefix(mod, "node:")
	if hadNodePrefix {
		mod = strings.TrimPrefix(mod, "node:")
	}
	if mod == "" {
		return "", "", false
	}
	if support, known := runtimeNodeSupport[mod]; known {
		return mod, support, true
	}
	base := mod
	if i := strings.IndexByte(base, '/'); i > 0 {
		base = base[:i]
	}
	if nodeBuiltinNames[mod] || nodeBuiltinNames[base] || hadNodePrefix {
		return mod, "unsupported", true
	}
	return mod, "unknown", true
}

// ScanStaticNodeRequires recursively scans JS files under the game's js/
// directory (including js/plugins and nested plugin folders) for CommonJS
// require, ESM import/export-from and dynamic import() bare module references,
// classifying them against the embedded runtime.
func (a *App) ScanStaticNodeRequires(g Game) ([]StaticRequire, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	gfs, err := a.gameStorageFor(g)
	if err != nil {
		return nil, err
	}
	webRel := gameWebPrefix(g)
	scanRoot := joinGameRel(webRel, "js")
	type acc struct {
		count int
		files []string
		seen  map[string]bool
		supp  string
	}
	found := map[string]*acc{}
	scannedFiles := 0
	totalBytes := 0
	dirsScanned := 0
	const maxFiles = 400
	const maxFileBytes = 512 << 10
	const maxTotalBytes = 16 << 20
	const maxDirs = 200
	queue := []string{scanRoot}
	for len(queue) > 0 && scannedFiles < maxFiles && dirsScanned < maxDirs {
		dir := queue[0]
		queue = queue[1:]
		entries, err := gfs.List(ctx, dir)
		if err != nil {
			if storageErrorIsNotFound(err) {
				continue
			}
			if dir == scanRoot && isStorageUnavailable(err) {
				return []StaticRequire{}, nil
			}
			continue
		}
		dirsScanned++
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name, ".") {
				continue
			}
			rel := joinGameRel(dir, ent.Name)
			if ent.IsDir {
				low := strings.ToLower(ent.Name)
				if low == "node_modules" || low == "save" || low == "_rmo" {
					continue
				}
				queue = append(queue, rel)
				continue
			}
			lower := strings.ToLower(ent.Name)
			if !strings.HasSuffix(lower, ".js") && !strings.HasSuffix(lower, ".mjs") && !strings.HasSuffix(lower, ".cjs") {
				continue
			}
			if scannedFiles >= maxFiles || totalBytes >= maxTotalBytes {
				break
			}
			data, err := gfs.ReadFile(ctx, rel, maxFileBytes)
			if err != nil || len(data) == 0 {
				continue
			}
			scannedFiles++
			totalBytes += len(data)
			display := strings.TrimPrefix(rel, webRel+"/")
			display = strings.TrimPrefix(display, "/")
			if display == "" {
				display = rel
			}
			text := string(data)
			for _, re := range staticDependencyPatterns {
				for _, m := range re.FindAllStringSubmatch(text, -1) {
					raw := ""
					if len(m) > 1 {
						raw = m[1]
					}
					mod, support, ok := classifyStaticNodeRequire(raw)
					if !ok {
						continue
					}
					item := found[mod]
					if item == nil {
						item = &acc{seen: map[string]bool{}, supp: support}
						found[mod] = item
					}
					if support != "full" && (item.supp == "full" || support == "unsupported") {
						item.supp = support
					}
					item.count++
					if !item.seen[display] && len(item.files) < 5 {
						item.seen[display] = true
						item.files = append(item.files, display)
					}
				}
			}
		}
	}
	out := make([]StaticRequire, 0, len(found))
	for mod, item := range found {
		out = append(out, StaticRequire{Module: mod, Count: item.count, Support: item.supp, Files: item.files})
	}
	rank := func(s string) int {
		switch s {
		case "unsupported":
			return 0
		case "partial":
			return 1
		case "unknown":
			return 2
		default:
			return 3
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i].Support), rank(out[j].Support); ri != rj {
			return ri < rj
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Module < out[j].Module
	})
	return out, nil
}
