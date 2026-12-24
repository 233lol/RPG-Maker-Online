package main

import (
	"database/sql"
	"fmt"
	"testing"
)

func TestAddAuditTrimsInBatches(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	countRows := func() int64 {
		t.Helper()
		var n int64
		if err := st.rdb().QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	newestDetail := func() string {
		t.Helper()
		var detail string
		if err := st.rdb().QueryRow(`SELECT detail FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}

	// Crossing the limit once trims a whole batch instead of running a DELETE
	// on every insert, leaving the newest auditKeep-auditTrimSlack entries.
	for i := 0; i < auditKeep+1; i++ {
		st.AddAudit(nil, "alice", "login", fmt.Sprintf("entry-%d", i), "127.0.0.1")
	}
	wantAfterFirstTrim := int64(auditKeep - auditTrimSlack)
	if got := countRows(); got != wantAfterFirstTrim {
		t.Fatalf("count after first trim = %d, want %d", got, wantAfterFirstTrim)
	}
	if got := newestDetail(); got != fmt.Sprintf("entry-%d", auditKeep) {
		t.Fatalf("newest audit detail = %q", got)
	}

	// No trimming happens until the limit is crossed again.
	for i := 0; i < auditTrimSlack; i++ {
		st.AddAudit(nil, "alice", "login", "more", "127.0.0.1")
	}
	if got := countRows(); got != auditKeep {
		t.Fatalf("count at hard limit = %d, want %d", got, auditKeep)
	}
	st.AddAudit(nil, "alice", "login", "over", "127.0.0.1")
	if got := countRows(); got != wantAfterFirstTrim {
		t.Fatalf("count after second trim = %d, want %d", got, wantAfterFirstTrim)
	}
	if got := newestDetail(); got != "over" {
		t.Fatalf("newest audit detail after second trim = %q", got)
	}
}

func TestTrimAuditAndInvalidateCount(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// Bulk-load rows directly to exercise the authoritative TrimAudit path.
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO audit_logs(user_id,username,action,detail,ip,created_at) VALUES(NULL,?,?,?,?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < auditKeep+50; i++ {
		if _, err := stmt.Exec("bob", "login", fmt.Sprintf("bulk-%d", i), "10.0.0.1", int64(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	st.invalidateAuditCount()
	if err := st.TrimAudit(); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err := st.rdb().QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != int64(auditKeep-auditTrimSlack) {
		t.Fatalf("count after TrimAudit = %d, want %d", n, auditKeep-auditTrimSlack)
	}
	var newest string
	if err := st.rdb().QueryRow(`SELECT detail FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&newest); err != nil {
		if err == sql.ErrNoRows {
			t.Fatal("audit table unexpectedly empty")
		}
		t.Fatal(err)
	}
	if newest != fmt.Sprintf("bulk-%d", auditKeep+49) {
		t.Fatalf("newest detail = %q", newest)
	}
}
