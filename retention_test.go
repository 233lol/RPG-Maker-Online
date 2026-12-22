package main

import (
	"testing"
	"time"
)

func TestPruneRetentionData(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateUser("retention_user", "hash", "user")
	if err != nil {
		t.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "ret", Name: "Retention", Engine: "mv", RootPath: "/tmp/ret", WebRoot: "/tmp/ret"})
	if err != nil {
		t.Fatal(err)
	}

	old := time.Now().AddDate(0, 0, -60).Unix()
	recent := time.Now().Unix()
	for _, ts := range []int64{old, recent} {
		if _, err := st.db.Exec(`INSERT INTO game_events(game_id,user_id,level,message,created_at) VALUES(?,?,?,?,?)`,
			g.ID, u.ID, "warn", "msg", ts); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`INSERT INTO audit_logs(user_id,username,action,detail,ip,created_at) VALUES(?,?,?,?,?,?)`,
			u.ID, u.Username, "test", "detail", "127.0.0.1", ts); err != nil {
			t.Fatal(err)
		}
	}
	oldDay := time.Now().AddDate(0, 0, -400).Format("2006-01-02")
	recentDay := time.Now().Format("2006-01-02")
	for _, day := range []string{oldDay, recentDay} {
		if _, err := st.db.Exec(`INSERT INTO playtime_daily(user_id,game_id,day,seconds) VALUES(?,?,?,?)`,
			u.ID, g.ID, day, 60); err != nil {
			t.Fatal(err)
		}
	}

	cutoff := time.Now().AddDate(0, 0, -30).Unix()
	if n, err := st.PruneOldEvents(cutoff); err != nil || n != 1 {
		t.Fatalf("PruneOldEvents = %d, %v; want 1, nil", n, err)
	}
	if n, err := st.PruneOldAuditLogs(cutoff); err != nil || n != 1 {
		t.Fatalf("PruneOldAuditLogs = %d, %v; want 1, nil", n, err)
	}
	if n, err := st.PruneOldPlaytime(time.Now().AddDate(0, 0, -365).Format("2006-01-02")); err != nil || n != 1 {
		t.Fatalf("PruneOldPlaytime = %d, %v; want 1, nil", n, err)
	}

	var events, audits, playtime int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM game_events`).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_logs`).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM playtime_daily`).Scan(&playtime); err != nil {
		t.Fatal(err)
	}
	if events != 1 || audits != 1 || playtime != 1 {
		t.Fatalf("remaining events=%d audits=%d playtime=%d; want 1 each", events, audits, playtime)
	}
}
