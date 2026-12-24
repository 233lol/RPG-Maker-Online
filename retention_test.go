package main

import (
	"strings"
	"testing"
	"time"
)

func TestAutoSnapshotMaxBytesEvictsOldestAuto(t *testing.T) {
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
	autoSnaps := func() []Snapshot {
		t.Helper()
		list, err := st.ListSnapshots(uid, gid)
		if err != nil {
			t.Fatal(err)
		}
		out := []Snapshot{}
		for _, s := range list {
			if s.Auto {
				out = append(out, s)
			}
		}
		return out
	}

	// Each snapshot holds a 10-byte save; cap allows two snapshots.
	st.SetRetentionLimits(RetentionLimits{AutoSnapshotMaxBytes: 24})
	for i, content := range []string{"0123456789", "abcdefghij", "klmnopqrst"} {
		put(content)
		if n, err := st.CreateAutoSnapshots(day, 5, 10, 1000+int64(i)*int64(day.Seconds()+1)); err != nil || n != 1 {
			t.Fatalf("auto snapshot %d: n=%d err=%v", i, n, err)
		}
	}
	list := autoSnaps()
	if len(list) != 2 || list[0].TotalSize+list[1].TotalSize > 24 {
		t.Fatalf("auto snapshots after cap eviction = %+v", list)
	}
	_, entries, err := st.GetSnapshot(uid, gid, list[0].ID)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "klmnopqrst" {
		t.Fatalf("newest auto snapshot entries=%+v err=%v", entries, err)
	}

	// A cap smaller than the newest snapshot keeps that snapshot (possibly over
	// the cap) and removes the older automatic snapshots.
	st.SetRetentionLimits(RetentionLimits{AutoSnapshotMaxBytes: 5})
	put("zzzz")
	if n, err := st.CreateAutoSnapshots(day, 5, 10, 1000+3*int64(day.Seconds()+1)); err != nil || n != 1 {
		t.Fatalf("oversized auto snapshot: n=%d err=%v", n, err)
	}
	list = autoSnaps()
	if len(list) != 1 || list[0].TotalSize != 4 {
		t.Fatalf("oversized auto snapshot list = %+v", list)
	}
	_, entries, err = st.GetSnapshot(uid, gid, list[0].ID)
	if err != nil || len(entries) != 1 || string(entries[0].Data) != "zzzz" {
		t.Fatalf("oversized newest auto snapshot entries=%+v err=%v", entries, err)
	}
}

func TestHistoryFileMaxBytesTrimsOldestRevisions(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	uid := int64(1)
	gid := env.game.ID

	put := func(content string) SaveMeta {
		t.Helper()
		meta, err := st.ManagerPutSave(uid, gid, "slot1.rpgsave", []byte(content), sha256bytes([]byte(content)), "game", 10)
		if err != nil {
			t.Fatal(err)
		}
		return meta
	}
	versions := func(fileID int64) []int64 {
		t.Helper()
		revs, err := st.ListRevisions(fileID)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]int64, 0, len(revs))
		for _, r := range revs {
			out = append(out, r.Version)
		}
		return out
	}

	st.SetRetentionLimits(RetentionLimits{HistoryFileMaxBytes: 10})
	meta := put("aaaa") // 4 bytes
	meta = put("bbbb")  // +4 = 8
	if got := versions(meta.ID); len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Fatalf("revisions before cap = %v", got)
	}
	meta = put("cccc") // 12 > 10: oldest v1 removed
	if got := versions(meta.ID); len(got) != 2 || got[0] != 3 || got[1] != 2 {
		t.Fatalf("revisions after cap = %v", got)
	}
	// A single revision larger than the cap is still kept as the newest.
	meta = put(strings.Repeat("x", 32))
	if got := versions(meta.ID); len(got) != 1 || got[0] != 4 {
		t.Fatalf("revisions with oversized newest = %v", got)
	}
	rev, err := st.GetRevision(meta.ID, 4)
	if err != nil || string(rev.Data) != strings.Repeat("x", 32) {
		t.Fatalf("newest revision content err=%v data=%q", err, rev.Data)
	}
}

func TestEnforceRetentionLimits(t *testing.T) {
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

	// Build 3 auto snapshots (10 bytes each) and 3 revisions (4 bytes each)
	// before any limits are configured.
	for i, content := range []string{"0123456789", "abcdefghij", "klmnopqrst"} {
		put(content)
		if n, err := st.CreateAutoSnapshots(day, 5, 10, 1000+int64(i)*int64(day.Seconds()+1)); err != nil || n != 1 {
			t.Fatalf("auto snapshot %d: n=%d err=%v", i, n, err)
		}
	}
	put("aaaa")
	put("bbbb")
	put("cccc")

	all, err := st.ListSnapshots(uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("snapshots=%d, want 3", len(all))
	}
	oldest := all[len(all)-1]
	if _, err := st.UpdateSnapshot(uid, gid, oldest.ID, oldest.Name, oldest.Note, true); err != nil {
		t.Fatal(err)
	}
	files, err := st.ListSaveMetas(uid, gid)
	if err != nil || len(files) != 1 {
		t.Fatalf("saves=%v err=%v", files, err)
	}

	st.SetRetentionLimits(RetentionLimits{AutoSnapshotMaxBytes: 15, HistoryFileMaxBytes: 10})
	snapsDeleted, revsDeleted, err := st.EnforceRetentionLimits()
	if err != nil {
		t.Fatal(err)
	}
	if snapsDeleted != 1 || revsDeleted != 4 {
		t.Fatalf("pruned snapshots=%d revisions=%d, want 1/4", snapsDeleted, revsDeleted)
	}
	remaining, err := st.ListSnapshots(uid, gid)
	if err != nil {
		t.Fatal(err)
	}
	// The locked oldest and the newest auto snapshot remain; the middle one is
	// evicted.
	if len(remaining) != 2 || remaining[0].ID != all[0].ID || remaining[1].ID != oldest.ID || !remaining[1].Locked {
		t.Fatalf("remaining snapshots = %+v", remaining)
	}
	revs, err := st.ListRevisions(files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 2 || revs[0].Version != 6 || revs[1].Version != 5 {
		t.Fatalf("remaining revisions = %+v", revs)
	}

	// Idempotent once within limits.
	snapsDeleted, revsDeleted, err = st.EnforceRetentionLimits()
	if err != nil || snapsDeleted != 0 || revsDeleted != 0 {
		t.Fatalf("second pass pruned %d/%d err=%v", snapsDeleted, revsDeleted, err)
	}
}
