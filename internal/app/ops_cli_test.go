package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpsCLIUserBackupRestoreDoctor(t *testing.T) {
	dir := testTempDir(t)
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin("admin", "hash")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	t.Setenv("RMO_DATA_DIR", dir)

	// user create / passwd / disable / enable / delete
	if code := runUserCLI([]string{"create", "opsuser", "-role", "admin", "-password", "password123"}); code != 0 {
		t.Fatalf("user create exit=%d", code)
	}
	st, _ = OpenStore(dir)
	u, err := st.GetUserByUsername("opsuser")
	if err != nil || u.Role != "admin" {
		t.Fatalf("created user = %+v, %v", u, err)
	}
	if code := runUserCLI([]string{"passwd", "opsuser", "-password", "newpassword123"}); code != 0 {
		t.Fatalf("user passwd exit=%d", code)
	}
	u, _ = st.GetUserByUsername("opsuser")
	if !verifyPassword("newpassword123", u.PasswordHash) {
		t.Fatal("password was not updated")
	}
	if code := runUserCLI([]string{"disable", "opsuser"}); code != 0 {
		t.Fatalf("user disable exit=%d", code)
	}
	u, _ = st.GetUserByUsername("opsuser")
	if !u.Disabled {
		t.Fatal("user not disabled")
	}
	if code := runUserCLI([]string{"enable", "opsuser"}); code != 0 {
		t.Fatalf("user enable exit=%d", code)
	}
	u, _ = st.GetUserByUsername("opsuser")
	if u.Disabled {
		t.Fatal("user still disabled")
	}
	st.Close()

	// Create encrypted backup, then modify DB and restore it.
	backupPath := filepath.Join(testTempDir(t), "manual.db")
	t.Setenv("RMO_BACKUP_ENCRYPTION_KEY", "ops-backup-pass")
	if code := runBackupCLI([]string{"-data", dir, backupPath}); code != 0 {
		t.Fatalf("backup exit=%d", code)
	}
	encPath := backupPath + ".enc"
	if _, err := os.Stat(encPath); err != nil {
		t.Fatalf("encrypted backup missing: %v", err)
	}
	if code := runUserCLI([]string{"create", "afterbackup", "-password", "password123"}); code != 0 {
		t.Fatalf("create after backup exit=%d", code)
	}
	if code := runRestoreCLI([]string{"-yes", "-data", dir, encPath}); code != 0 {
		t.Fatalf("restore exit=%d", code)
	}
	st, _ = OpenStore(dir)
	if _, err := st.GetUserByUsername("afterbackup"); err == nil {
		t.Fatal("restore did not revert database to backup state")
	}
	if _, err := st.GetUserByUsername("opsuser"); err != nil {
		t.Fatal("backup user missing after restore")
	}
	// Ensure last admin cannot be deleted while another admin exists, then succeeds.
	if code := runUserCLI([]string{"delete", "admin"}); code != 0 {
		t.Fatalf("delete admin exit=%d", code)
	}
	if code := runUserCLI([]string{"delete", "opsuser"}); code == 0 {
		t.Fatal("deleting the last admin should fail")
	}
	_ = admin
	st.Close()

	// doctor runs and returns 0 with the initialized data directory.
	if code := runDoctorCLI([]string{"-data", dir}); code != 0 {
		t.Fatalf("doctor exit=%d", code)
	}
}
