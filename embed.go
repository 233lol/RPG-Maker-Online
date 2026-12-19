package main

import (
	"embed"
	"io/fs"
)

//go:embed all:web/admin/dist web/runtime/dist
var embeddedFS embed.FS

// The cheat UI is built from the third_party/cheat-ui submodule and embedded
// into the binary so every registered game gets /cheat/* without touching any
// game files. Generated JS assets may be absent in a fresh submodule checkout;
// in that case embeddedCheatFS reports unavailable instead of failing the build.
//
//go:embed all:third_party/cheat-ui/cheat-engine/www/cheat
var cheatEmbedFS embed.FS

const cheatEmbedRoot = "third_party/cheat-ui/cheat-engine/www/cheat"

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

func adminDistFS() fs.FS {
	sub, err := fs.Sub(embeddedFS, "web/admin/dist")
	if err != nil {
		panic(err)
	}
	return sub
}

func runtimeJS() []byte {
	b, err := embeddedFS.ReadFile("web/runtime/dist/runtime.js")
	if err != nil {
		panic(err)
	}
	return b
}
