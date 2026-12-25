package app

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"sync"
	"testing"
	"time"
)

func openPGTestStoreWithOptions(t *testing.T, writeConns int) *Store {
	t.Helper()
	base := pgTestBaseURL(t)
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	schema := "rmo_test_" + randomTestSuffix(6)
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		admin.Close()
		t.Fatalf("create temp schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`)
		_ = admin.Close()
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	st, err := OpenStoreWithOptions(t.TempDir(), u.String(), StoreOptions{ReadConns: 2, WriteConns: writeConns})
	if err != nil {
		t.Fatalf("open PostgreSQL store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSQLiteIgnoresWriteConns(t *testing.T) {
	st, err := OpenStoreWithOptions(t.TempDir(), "", StoreOptions{ReadConns: 1, WriteConns: 8})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := st.db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("SQLite write pool max conns = %d, want 1", got)
	}
}

func TestPGRestoreReservesWritePoolConnections(t *testing.T) {
	st := openPGTestStoreWithOptions(t, 4)
	held, err := st.reserveWritePoolConnections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 3 {
		_ = st.Close()
		t.Fatalf("held conns = %d, want 3", len(held))
	}
	blocked := make(chan error, 1)
	go func() {
		_, err := st.db.Exec(`INSERT INTO app_settings(key,value) VALUES(?,?)`, "restore_block_test", "1")
		blocked <- err
	}()
	select {
	case err := <-blocked:
		t.Fatalf("direct write was not blocked by reserved write pool: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	// The restore transaction itself can still acquire the last connection.
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback()
	for _, conn := range held {
		_ = conn.Close()
	}
	select {
	case err := <-blocked:
		if err != nil {
			t.Fatalf("blocked direct write failed after release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("direct write did not resume after restore released the write pool")
	}
}

func TestPGWritePoolPreservesSaveConflictAndQuota(t *testing.T) {
	st := openPGTestStoreWithOptions(t, 4)
	if got := st.db.Stats().MaxOpenConnections; got != 4 {
		t.Fatalf("write pool max conns = %d, want 4", got)
	}
	u, err := st.CreateUser("pooluser", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "poolgame", Name: "Pool", Engine: "mv", RootPath: "/tmp/poolgame", WebRoot: "/tmp/poolgame/www", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Two concurrent creates for the same file with base version 0: exactly one
	// must win and the other must observe a clean conflict, not a unique error.
	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			data := []byte("payload-" + string(rune('a'+i)))
			_, errs[i] = st.PutSaveFile(u.ID, g.ID, "same.rpgsave", data, sha256hex(string(data)), 0, "game", 10)
		}(i)
	}
	close(start)
	wg.Wait()
	ok, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, errConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatalf("concurrent creates: ok=%d conflicts=%d (%v)", ok, conflicts, errs)
	}

	// Quota is enforced under concurrency: two 8-byte files against a 10-byte
	// quota must leave exactly one file committed.
	if err := st.DeleteAllSaves(u.ID, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateUserQuota(u.ID, 10); err != nil {
		t.Fatal(err)
	}
	errs = make([]error, 2)
	start = make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			data := []byte("12345678")
			_, errs[i] = st.PutSaveFile(u.ID, g.ID, "quota-"+string(rune('a'+i))+".rpgsave", data, sha256hex(string(data)), 0, "game", 10)
		}(i)
	}
	close(start)
	wg.Wait()
	ok, quotaErrs := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, errQuotaExceeded):
			quotaErrs++
		default:
			t.Fatalf("unexpected quota error: %v", err)
		}
	}
	if ok != 1 || quotaErrs != 1 {
		t.Fatalf("concurrent quota: ok=%d exceeded=%d (%v)", ok, quotaErrs, errs)
	}
	var total int64
	if err := st.rdb().QueryRow(`SELECT COALESCE(SUM(size),0) FROM save_files WHERE user_id=? AND deleted_at IS NULL`, u.ID).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > 10 {
		t.Fatalf("quota exceeded after concurrent writes: total=%d", total)
	}
}

func TestPGWritePoolSerializesPerUserOnly(t *testing.T) {
	st := openPGTestStoreWithOptions(t, 4)
	userA, err := st.CreateUser("poola", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	userB, err := st.CreateUser("poolb", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "poolscope", Name: "Scope", Engine: "mv", RootPath: "/tmp/poolscope", WebRoot: "/tmp/poolscope/www", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Hold user A's advisory lock inside a transaction.
	locked := make(chan struct{})
	release := make(chan struct{})
	holdDone := make(chan error, 1)
	go func() {
		holdDone <- st.withTx(func(tx *sql.Tx) error {
			if err := st.lockUserTx(tx, userA.ID); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	// A write for another user must not wait for user A's lock.
	doneB := make(chan error, 1)
	go func() {
		_, err := st.PutSaveFile(userB.ID, g.ID, "b.rpgsave", []byte("b"), sha256hex("b"), 0, "game", 10)
		doneB <- err
	}()
	select {
	case err := <-doneB:
		if err != nil {
			t.Fatalf("user B write failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("user B write blocked behind user A's advisory lock")
	}

	// A write for user A must wait until the lock is released.
	doneA := make(chan error, 1)
	go func() {
		_, err := st.PutSaveFile(userA.ID, g.ID, "a.rpgsave", []byte("a"), sha256hex("a"), 0, "game", 10)
		doneA <- err
	}()
	select {
	case err := <-doneA:
		close(release)
		t.Fatalf("user A write completed while its lock was held: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-holdDone; err != nil {
		t.Fatalf("holder transaction failed: %v", err)
	}
	select {
	case err := <-doneA:
		if err != nil {
			t.Fatalf("user A write failed after release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("user A write did not resume after lock release")
	}
}
