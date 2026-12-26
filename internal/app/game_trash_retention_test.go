package app

import (
	"testing"
	"time"
)

func TestPurgeExpiredTrashRetention(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	if err := env.store.SoftDeleteGame(env.game.ID); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-40 * 24 * time.Hour).Unix()
	if _, err := env.store.db.Exec(`UPDATE games SET deleted_at=? WHERE id=?`, old, env.game.ID); err != nil {
		t.Fatal(err)
	}
	// Disabled by default.
	if n, err := env.app.PurgeExpiredTrash(time.Now()); err != nil || n != 0 {
		t.Fatalf("disabled purge n=%d err=%v", n, err)
	}
	env.app.cfg.TrashRetentionDays = 30
	if n, err := env.app.PurgeExpiredTrash(time.Now()); err != nil || n != 1 {
		t.Fatalf("purge n=%d err=%v", n, err)
	}
	if items, _ := env.store.ListTrashedGames(); len(items) != 0 {
		t.Fatalf("trash after retention purge = %+v", items)
	}
	if _, err := env.store.GetGame(env.game.ID); err == nil {
		t.Fatalf("purged game still exists")
	}
}
