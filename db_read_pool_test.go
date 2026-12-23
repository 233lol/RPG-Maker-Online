package main

import (
	"testing"
	"time"
)

func TestReadPoolDisabledWithSingleConnection(t *testing.T) {
	st, err := OpenStoreWithOptions(t.TempDir(), "", StoreOptions{ReadConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.rdb() != st.db {
		t.Fatal("ReadConns=1 should route reads through the serialized write connection")
	}
}

func TestDedicatedReadPoolDoesNotBlockOnWriteTransaction(t *testing.T) {
	env := newTestEnv(t)
	if env.store.rdb() == env.store.db {
		t.Fatal("expected a dedicated read pool with the default configuration")
	}

	tx, err := env.store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO user_groups(name,note,created_at,updated_at) VALUES('locked','',1,1)`); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := env.store.CountUsers()
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("concurrent read failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked behind an open write transaction")
	}

	// The uncommitted group must stay invisible to the read pool.
	groups, err := env.store.ListUserGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == "locked" {
			t.Fatal("read pool observed an uncommitted transaction")
		}
	}
}
