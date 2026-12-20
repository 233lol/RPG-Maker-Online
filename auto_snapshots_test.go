package main

import (
	"strings"
	"testing"
	"time"
)

func TestAutoSnapshotsAndRetention(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID
	day := 24 * time.Hour

	put := func(content string) {
		t.Helper()
		if _, err := st.ManagerPutSave(uid, gid, "slot1.rpgsave", []byte(content), sha256bytes([]byte(content)), "game", 10); err != nil {
			t.Fatal(err)
		}
	}
	snaps := func() []Snapshot {
		t.Helper()
		list, err := st.ListSnapshots(uid, gid)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}

	// No saves yet: nothing to snapshot.
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000); err != nil || n != 0 {
		t.Fatalf("empty auto snapshot n=%d err=%v", n, err)
	}

	put("v1")
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000); err != nil || n != 1 {
		t.Fatalf("first auto snapshot n=%d err=%v", n, err)
	}
	list := snaps()
	if len(list) != 1 || !list[0].Auto || !strings.HasPrefix(list[0].Name, "自动快照 ") {
		t.Fatalf("unexpected auto snapshots: %+v", list)
	}
	_, entries, err := st.GetSnapshot(uid, gid, list[0].ID)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "v1" {
		t.Fatalf("auto snapshot entries=%+v err=%v", entries, err)
	}

	// Within the interval: skipped.
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000+int64(time.Hour.Seconds())); err != nil || n != 0 {
		t.Fatalf("early auto snapshot n=%d err=%v", n, err)
	}
	// Interval elapsed but content unchanged: skipped.
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000+int64(day.Seconds())+60); err != nil || n != 0 {
		t.Fatalf("unchanged auto snapshot n=%d err=%v", n, err)
	}
	if len(snaps()) != 1 {
		t.Fatalf("unchanged saves created a duplicate snapshot")
	}

	// Content changes after the interval: a new snapshot is created.
	put("v2")
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000+int64(day.Seconds())+120); err != nil || n != 1 {
		t.Fatalf("changed auto snapshot n=%d err=%v", n, err)
	}
	put("v3")
	if n, err := st.CreateAutoSnapshots(day, 2, 5, 1000+2*int64(day.Seconds())+180); err != nil || n != 1 {
		t.Fatalf("rotation auto snapshot n=%d err=%v", n, err)
	}
	list = snaps()
	if len(list) != 2 {
		t.Fatalf("auto snapshot keep=2, got %d", len(list))
	}
	_, entries, err = st.GetSnapshot(uid, gid, list[0].ID)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "v3" {
		t.Fatalf("latest auto snapshot entries=%+v err=%v", entries, err)
	}

	// Disabled interval is a no-op.
	if n, err := st.CreateAutoSnapshots(0, 2, 5, 1000+3*int64(day.Seconds())); err != nil || n != 0 {
		t.Fatalf("disabled auto snapshot n=%d err=%v", n, err)
	}
}

func TestAutoSnapshotLimitAndManualEviction(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID
	day := 24 * time.Hour

	put := func(content string) {
		t.Helper()
		if _, err := st.ManagerPutSave(uid, gid, "slot1.rpgsave", []byte(content), sha256bytes([]byte(content)), "game", 10); err != nil {
			t.Fatal(err)
		}
	}
	put("a")

	// Manual snapshots consume the shared limit.
	if _, err := st.CreateSnapshot(uid, gid, "manual-1", "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSnapshot(uid, gid, "manual-2", "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSnapshot(uid, gid, "manual-3", "", 2); err != errSnapshotLimit {
		t.Fatalf("manual over limit err=%v, want errSnapshotLimit", err)
	}

	// Automatic snapshots skip when the limit is filled by manual snapshots.
	put("b")
	if n, err := st.CreateAutoSnapshots(day, 2, 2, 1000); err != nil || n != 0 {
		t.Fatalf("auto snapshot over manual limit n=%d err=%v", n, err)
	}

	// With room, automatic snapshots respect keep and manual creation evicts the
	// oldest automatic snapshot instead of failing at the limit.
	if _, err := st.CreateAutoSnapshots(day, 1, 3, 2000); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CreateAutoSnapshots(day, 1, 3, 2000); n != 0 {
		t.Fatalf("unexpected duplicate auto snapshot")
	}
	put("c")
	if n, err := st.CreateAutoSnapshots(day, 1, 3, 2000+int64(day.Seconds())); err != nil || n != 1 {
		t.Fatalf("auto snapshot after change n=%d err=%v", n, err)
	}
	list, err := st.ListSnapshots(uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	// manual-1, manual-2, auto (keep=1) => limit 3.
	if len(list) != 3 {
		t.Fatalf("snapshots=%d, want 3", len(list))
	}
	autoCount := 0
	for _, s := range list {
		if s.Auto {
			autoCount++
		}
	}
	if autoCount != 1 {
		t.Fatalf("auto snapshots=%d, want 1", autoCount)
	}

	// Manual creation at the limit evicts the oldest automatic snapshot.
	if _, err := st.CreateSnapshot(uid, gid, "manual-3", "", 3); err != nil {
		t.Fatalf("manual snapshot at limit with auto present: %v", err)
	}
	list, _ = st.ListSnapshots(uid, gid)
	for _, s := range list {
		if s.Auto {
			t.Fatalf("automatic snapshot should have been evicted: %+v", list)
		}
	}
	if len(list) != 3 {
		t.Fatalf("snapshots=%d, want 3", len(list))
	}
}

func TestRunAutoSnapshotsConfig(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID
	if _, err := st.ManagerPutSave(uid, gid, "slot1.rpgsave", []byte("content"), sha256bytes([]byte("content")), "game", 10); err != nil {
		t.Fatal(err)
	}

	// Zero hours disables the job even when called directly.
	if n, err := env.app.RunAutoSnapshots(time.Unix(1000, 0)); err != nil || n != 0 {
		t.Fatalf("disabled RunAutoSnapshots n=%d err=%v", n, err)
	}

	env.app.cfg.AutoSnapshotHours = 24
	env.app.cfg.AutoSnapshotKeep = 5
	if n, err := env.app.RunAutoSnapshots(time.Unix(1000, 0)); err != nil || n != 1 {
		t.Fatalf("RunAutoSnapshots n=%d err=%v", n, err)
	}
	if n, err := env.app.RunAutoSnapshots(time.Unix(1000+3600, 0)); err != nil || n != 0 {
		t.Fatalf("early RunAutoSnapshots n=%d err=%v", n, err)
	}
}

func TestPruneOldRevisions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID

	put := func(name, content string) {
		t.Helper()
		if _, err := st.ManagerPutSave(uid, gid, name, []byte(content), sha256bytes([]byte(content)), "game", 10); err != nil {
			t.Fatal(err)
		}
	}
	put("a.rpgsave", "a1")
	put("a.rpgsave", "a2")
	put("a.rpgsave", "a3")
	put("b.rpgsave", "b1")

	ts := int64(10_000_000)
	day := int64(24 * time.Hour / time.Second)
	files, err := st.ListSaveMetas(uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	var fileA int64
	for _, f := range files {
		if f.Name == "a.rpgsave" {
			fileA = f.ID
		}
	}
	if fileA == 0 {
		t.Fatal("missing a.rpgsave")
	}
	// Make a's revisions old (v1, v2, v3) and b's only revision old too.
	for v, age := range map[int]int64{1: 30, 2: 10, 3: 1} {
		if _, err := st.db.Exec(`UPDATE save_revisions SET created_at=? WHERE save_file_id=? AND version=?`, ts-age*day, fileA, v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`UPDATE save_revisions SET created_at=? WHERE save_file_id NOT IN (?)`, ts-30*day, fileA); err != nil {
		t.Fatal(err)
	}

	if n, err := st.PruneOldRevisions(0, ts); err != nil || n != 0 {
		t.Fatalf("disabled prune n=%d err=%v", n, err)
	}
	n, err := st.PruneOldRevisions(7*24*time.Hour, ts)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("pruned=%d, want 2", n)
	}
	var remaining int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM save_revisions WHERE save_file_id=?`, fileA).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("a revisions remaining=%d, want 1", remaining)
	}
	var newest int
	if err := st.db.QueryRow(`SELECT version FROM save_revisions WHERE save_file_id=?`, fileA).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if newest != 3 {
		t.Fatalf("kept version=%d, want 3", newest)
	}
	// b's only (old) revision must be kept so the history is never emptied.
	var bCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM save_revisions r JOIN save_files f ON f.id=r.save_file_id WHERE f.name='b.rpgsave'`).Scan(&bCount); err != nil {
		t.Fatal(err)
	}
	if bCount != 1 {
		t.Fatalf("b revisions=%d, want 1", bCount)
	}
}
