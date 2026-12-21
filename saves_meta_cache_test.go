package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGameDataCacheReloadsAfterGameUpdate(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()

	gd := env.app.gameDataFor(env.game)
	if len(gd.actors) < 2 || gd.actors[1].Name != "Alice" {
		t.Fatalf("initial actors = %+v", gd.actors)
	}
	// Mutating the per-request global list must not leak into the cached base.
	gd.global = []*globalSaveEntry{{Title: "leak"}}

	actorsPath := filepath.Join(env.gameDir, "www", "data", "Actors.json")
	if err := os.WriteFile(actorsPath, []byte(`[null,{"name":"Zed"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	same := env.app.gameDataFor(env.game)
	if same.actors[1].Name != "Alice" {
		t.Fatalf("same updated_at should reuse cached game data, got %+v", same.actors)
	}
	if same.global != nil {
		t.Fatal("cached game data leaked mutable global save state")
	}

	updated := env.game
	updated.UpdatedAt++
	fresh := env.app.gameDataFor(updated)
	if len(fresh.actors) < 2 || fresh.actors[1].Name != "Zed" {
		t.Fatalf("updated game data not reloaded: %+v", fresh.actors)
	}
}
