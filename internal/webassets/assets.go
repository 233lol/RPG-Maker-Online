package webassets

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sync"
)

// Assets carries the build-time embedded web/cheat files supplied by the root
// main package. Go's //go:embed paths are relative to the source file, so the
// directives stay at the repository root while the application lives here.
type Assets struct {
	AdminDist     fs.FS
	RuntimeJS     []byte
	WorkerJS      []byte
	CheatFS       fs.FS
	CheatEmbedded bool
}

var embeddedAssets Assets

// SetEmbeddedAssets installs the embedded assets used by the application. It is
// called once by the root entry point before Main (or by package tests).
func SetEmbeddedAssets(a Assets) {
	embeddedAssets = a
}

func CheatFS() (fs.FS, bool) {
	return embeddedAssets.CheatFS, embeddedAssets.CheatEmbedded
}

func AdminDistFS() fs.FS {
	if embeddedAssets.AdminDist == nil {
		panic("embedded admin assets were not initialized")
	}
	return embeddedAssets.AdminDist
}

func RuntimeJS() []byte {
	if len(embeddedAssets.RuntimeJS) == 0 {
		panic("embedded runtime bundle was not initialized")
	}
	return embeddedAssets.RuntimeJS
}

func WorkerJS() []byte {
	if len(embeddedAssets.WorkerJS) == 0 {
		panic("embedded worker bundle was not initialized")
	}
	return embeddedAssets.WorkerJS
}

var runtimeAssetOnce sync.Once
var runtimeAssetBytes []byte
var runtimeAssetHash string

// RuntimeAsset returns the embedded runtime bundle and its content hash. The
// hash is used both as the boot revision and as the HTTP ETag/cache key so it
// stays stable across restarts until the bundle is rebuilt.
func RuntimeAsset() ([]byte, string) {
	runtimeAssetOnce.Do(func() {
		b := RuntimeJS()
		sum := sha256.Sum256(b)
		runtimeAssetBytes = b
		runtimeAssetHash = hex.EncodeToString(sum[:8])
	})
	return runtimeAssetBytes, runtimeAssetHash
}

var workerAssetOnce sync.Once
var workerAssetBytes []byte
var workerAssetHash string

func WorkerAsset() ([]byte, string) {
	workerAssetOnce.Do(func() {
		b := WorkerJS()
		sum := sha256.Sum256(b)
		workerAssetBytes = b
		workerAssetHash = hex.EncodeToString(sum[:8])
	})
	return workerAssetBytes, workerAssetHash
}

// HasRuntimeBundles reports whether both embedded runtime bundles are present.
func HasRuntimeBundles() bool {
	return len(embeddedAssets.RuntimeJS) > 0 && len(embeddedAssets.WorkerJS) > 0
}
