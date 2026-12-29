package main

import (
	"embed"
	"io/fs"

	"rpgmaker-online/internal/webassets"
)

//go:embed all:web/admin/dist web/runtime/dist
var embeddedFS embed.FS

// The cheat UI is built from the third_party/cheat-ui submodule and embedded
// into the binary so every registered game gets /cheat/* without touching any
// game files. Generated JS assets may be absent in a fresh submodule checkout;
// in that case embeddedAssets reports cheat UI unavailable instead of failing
// the build.
//
//go:embed all:third_party/cheat-ui/cheat-engine/www/cheat
var cheatEmbedFS embed.FS

const cheatEmbedRoot = "third_party/cheat-ui/cheat-engine/www/cheat"

// loadEmbeddedAssets wires the root-relative //go:embed results into the
// internal/webassets package.
func loadEmbeddedAssets() webassets.Assets {
	adminDist, err := fs.Sub(embeddedFS, "web/admin/dist")
	if err != nil {
		panic(err)
	}
	runtimeJS, err := embeddedFS.ReadFile("web/runtime/dist/runtime.js")
	if err != nil {
		panic(err)
	}
	workerJS, err := embeddedFS.ReadFile("web/runtime/dist/worker.js")
	if err != nil {
		panic(err)
	}
	cheatFS, cheatEmbedded := embeddedCheatFS()
	return webassets.Assets{
		AdminDist:     adminDist,
		RuntimeJS:     runtimeJS,
		WorkerJS:      workerJS,
		CheatFS:       cheatFS,
		CheatEmbedded: cheatEmbedded,
	}
}

func embeddedCheatFS() (fs.FS, bool) {
	sub, err := fs.Sub(cheatEmbedFS, cheatEmbedRoot)
	if err != nil {
		return nil, false
	}
	st, err := fs.Stat(sub, "init/import.js")
	if err != nil || st.IsDir() {
		return nil, false
	}
	return sub, true
}

