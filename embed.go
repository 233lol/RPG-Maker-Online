package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sync"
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

var runtimeAssetOnce sync.Once
var runtimeAssetBytes []byte
var runtimeAssetHash string

// runtimeAsset returns the embedded runtime bundle and its content hash. The
// hash is used both as the boot revision and as the HTTP ETag/cache key so it
// stays stable across restarts until the bundle is rebuilt.
func runtimeAsset() ([]byte, string) {
	runtimeAssetOnce.Do(func() {
		b := runtimeJS()
		sum := sha256.Sum256(b)
		runtimeAssetBytes = b
		runtimeAssetHash = hex.EncodeToString(sum[:8])
	})
	return runtimeAssetBytes, runtimeAssetHash
}
