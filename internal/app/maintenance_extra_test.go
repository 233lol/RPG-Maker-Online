package app

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceTasksPruneAndCreateArtifacts(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	st := env.store
	admin, err := st.GetUser(1)
	if err != nil {
		t.Fatal(err)
	}
	userID, gameID := admin.ID, env.game.ID

	// Create a save with two revisions, then age the first one.
	put := func(content string) {
		t.Helper()
		if _, err := st.ManagerPutSave(userID, gameID, "file1.rpgsave", []byte(content), sha256bytes([]byte(content)), "game", 10); err != nil {
			t.Fatal(err)
		}
	}
	put("v1")
	put("v2")
	old := time.Now().AddDate(0, 0, -30).Unix()
	if _, err := st.db.Exec(`UPDATE save_revisions SET created_at=? WHERE version=1`, old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO game_events(game_id,user_id,level,message,created_at) VALUES(?,?,?,?,?)`,
		gameID, userID, "error", "old event", old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO playtime_daily(user_id,game_id,day,seconds) VALUES(?,?,?,?)`,
		userID, gameID, time.Now().AddDate(0, 0, -30).Format("2006-01-02"), 60); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO audit_logs(user_id,username,action,detail,ip,created_at) VALUES(?,?,?,?,?,?)`,
		userID, "admin", "old_action", "old", "", old); err != nil {
		t.Fatal(err)
	}

	env.app.cfg.HistoryMaxAgeDays = 7
	env.app.cfg.EventRetentionDays = 7
	env.app.cfg.PlaytimeRetentionDays = 7
	env.app.cfg.AuditRetentionDays = 7
	env.app.cfg.AutoSnapshotHours = 24
	env.app.cfg.BackupHours = 1
	env.app.cfg.BackupKeep = 2
	env.app.cfg.BackupDir = t.TempDir()

	env.app.runCleanupMaintenance()

	var revisions int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM save_revisions WHERE version=1`).Scan(&revisions); err != nil {
		t.Fatal(err)
	}
	if revisions != 0 {
		t.Fatalf("old save revision was not pruned")
	}
	var events int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM game_events`).Scan(&events); err != nil || events != 0 {
		t.Fatalf("old events = %d err=%v", events, err)
	}
	var playtime int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM playtime_daily`).Scan(&playtime); err != nil || playtime != 0 {
		t.Fatalf("old playtime rows = %d err=%v", playtime, err)
	}
	var audits int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action='old_action'`).Scan(&audits); err != nil || audits != 0 {
		t.Fatalf("old audit rows = %d err=%v", audits, err)
	}

	// Auto snapshot maintenance creates an automatic snapshot for the save
	// and is a no-op on the immediate second pass.
	env.app.runAutoSnapshotMaintenance()
	list, err := st.ListSnapshots(userID, gameID)
	if err != nil {
		t.Fatal(err)
	}
	foundAuto := false
	for _, snap := range list {
		if snap.Auto {
			foundAuto = true
		}
	}
	if !foundAuto {
		t.Fatalf("auto snapshot maintenance created no automatic snapshot: %+v", list)
	}
	env.app.runAutoSnapshotMaintenance()

	// Scheduled backup maintenance writes a verified backup file and skips a
	// second run within the configured interval.
	env.app.runBackupMaintenance()
	entries, err := os.ReadDir(env.app.cfg.BackupDir)
	if err != nil {
		t.Fatal(err)
	}
	backups := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), autoBackupPrefix) && strings.HasSuffix(e.Name(), ".db") {
			backups++
		}
	}
	if backups != 1 {
		t.Fatalf("scheduled backups = %d, want 1", backups)
	}
	env.app.runBackupMaintenance()
	entries, err = os.ReadDir(env.app.cfg.BackupDir)
	if err != nil {
		t.Fatal(err)
	}
	again := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), autoBackupPrefix) && strings.HasSuffix(e.Name(), ".db") {
			again++
		}
	}
	if again != 1 {
		t.Fatalf("second scheduled backup within interval = %d, want 1", again)
	}
}

func TestMaintenanceRetentionDisabledSkipsExtraWork(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.HistoryMaxAgeDays = 0
	env.app.cfg.EventRetentionDays = 0
	env.app.cfg.PlaytimeRetentionDays = 0
	env.app.cfg.AuditRetentionDays = 0
	env.app.cfg.AutoSnapshotHours = 0
	env.app.cfg.BackupHours = 0
	env.app.runCleanupMaintenance()
	env.app.runAutoSnapshotMaintenance()
	env.app.runBackupMaintenance()
}
