package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestBackupTablesCoverAllSchemaTables(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var schemaTables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		schemaTables = append(schemaTables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	listed := append([]string(nil), backupTables...)
	slices.Sort(schemaTables)
	slices.Sort(listed)
	if !slices.Equal(schemaTables, listed) {
		t.Fatalf("backupTables does not match schema tables:\n schema: %v\n backup: %v", schemaTables, listed)
	}
	seen := map[string]bool{}
	for _, name := range backupTables {
		if seen[name] {
			t.Fatalf("duplicate table in backupTables: %s", name)
		}
		seen[name] = true
	}
}

func TestRestoreFromFileRestoresAllApplicationTables(t *testing.T) {
	env := newTestEnv(t)
	if env.store.isPostgres() {
		t.Skip("SQLite restore path only")
	}
	env.setupAndRegister()
	admin, err := env.store.GetUserByUsername("admin")
	if err != nil {
		t.Fatal(err)
	}
	group, err := env.store.CreateUserGroup("Friends", "backup-test", []int64{admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetGameAccess(env.game.ID, "restricted", nil, []int64{group.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutRuntimePrefs(admin.ID, env.game.ID, []byte(`{"touch":true}`)); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.db")
	if err := env.store.BackupTo(backupPath); err != nil {
		t.Fatal(err)
	}

	// Mutate group/access/prefs after the backup.
	if err := env.store.SetGameAccess(env.game.ID, "public", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := env.store.DeleteUserGroup(group.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PutRuntimePrefs(admin.ID, env.game.ID, []byte(`{"touch":false}`)); err != nil {
		t.Fatal(err)
	}

	if err := env.store.RestoreFromFile(backupPath); err != nil {
		t.Fatal(err)
	}
	groups, err := env.store.ListUserGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Name != "Friends" || !slices.Equal(groups[0].MemberIDs, []int64{admin.ID}) {
		t.Fatalf("groups after restore = %+v", groups)
	}
	mode, _, groupIDs, err := env.store.GetGameAccess(env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "restricted" || !slices.Equal(groupIDs, []int64{group.ID}) {
		t.Fatalf("game access after restore mode=%q groups=%v", mode, groupIDs)
	}
	prefs, _, err := env.store.GetRuntimePrefs(admin.ID, env.game.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(prefs) != `{"touch":true}` {
		t.Fatalf("runtime prefs after restore = %s", prefs)
	}
}

func TestScheduledBackupIsAtomicAndVerified(t *testing.T) {
	env := newTestEnv(t)
	env.setupAndRegister()
	env.app.cfg.BackupDir = t.TempDir()
	env.app.cfg.BackupHours = 24
	base := time.Now().Truncate(time.Second)

	// A leftover temp file from a crashed run is ignored and cleaned up.
	stale := filepath.Join(env.app.cfg.BackupDir, autoBackupPrefix+base.Format(autoBackupLayout)+".db.tmp")
	if err := os.WriteFile(stale, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := env.app.RunScheduledBackup(base)
	if err != nil || p == "" {
		t.Fatalf("scheduled backup = %q, %v", p, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp file should be removed: %v", err)
	}
	if err := verifySQLiteBackup(p); err != nil {
		t.Fatalf("backup failed verification: %v", err)
	}
	corrupt := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corrupt, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifySQLiteBackup(corrupt); err == nil {
		t.Fatal("corrupt backup passed verification")
	}
}
