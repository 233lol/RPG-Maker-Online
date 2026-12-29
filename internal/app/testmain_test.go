package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"rpgmaker-online/internal/webassets"
	"testing"
)

func TestMain(m *testing.M) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		panic(err)
	}
	runtimeJS, err := os.ReadFile(filepath.Join(root, "web", "runtime", "dist", "runtime.js"))
	if err != nil {
		panic("missing embedded runtime bundle; run pnpm run build first: " + err.Error())
	}
	workerJS, err := os.ReadFile(filepath.Join(root, "web", "runtime", "dist", "worker.js"))
	if err != nil {
		panic("missing embedded worker bundle; run pnpm run build first: " + err.Error())
	}
	cheatRoot := filepath.Join(root, "third_party", "cheat-ui", "cheat-engine", "www", "cheat")
	var cheatFS fs.FS
	cheatEmbedded := false
	if st, err := os.Stat(filepath.Join(cheatRoot, "init", "import.js")); err == nil && !st.IsDir() {
		cheatFS = os.DirFS(cheatRoot)
		cheatEmbedded = true
	}
	webassets.SetEmbeddedAssets(webassets.Assets{
		AdminDist:     os.DirFS(filepath.Join(root, "web", "admin", "dist")),
		RuntimeJS:     runtimeJS,
		WorkerJS:      workerJS,
		CheatFS:       cheatFS,
		CheatEmbedded: cheatEmbedded,
	})
	os.Exit(m.Run())
}
