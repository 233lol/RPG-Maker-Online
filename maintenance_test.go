package main

import (
	"testing"
	"time"
)

func TestMaintenanceInterval(t *testing.T) {
	if got := (Config{}).maintenanceInterval(); got != 0 {
		t.Fatalf("zero config interval = %v, want 0 (disabled)", got)
	}
	if got := (Config{MaintenanceMinutes: -5}).maintenanceInterval(); got != 0 {
		t.Fatalf("negative interval = %v, want 0", got)
	}
	if got := (Config{MaintenanceMinutes: 1}).maintenanceInterval(); got != time.Minute {
		t.Fatalf("1 minute interval = %v", got)
	}
	if got := (Config{MaintenanceMinutes: 45}).maintenanceInterval(); got != 45*time.Minute {
		t.Fatalf("45 minute interval = %v", got)
	}
	if got := (Config{SnapshotCheckMinutes: 5}).snapshotCheckInterval(); got != 5*time.Minute {
		t.Fatalf("snapshot check interval = %v", got)
	}
	if got := (Config{}).snapshotCheckInterval(); got != 0 {
		t.Fatalf("zero snapshot check interval = %v", got)
	}
	if got := (Config{BackupCheckMinutes: 15}).backupCheckInterval(); got != 15*time.Minute {
		t.Fatalf("backup check interval = %v", got)
	}
	if got := (Config{BackupCheckMinutes: -1}).backupCheckInterval(); got != 0 {
		t.Fatalf("negative backup check interval = %v", got)
	}
}

func TestRunCleanupMaintenanceAndBackupTaskNoop(t *testing.T) {
	env := newTestEnv(t)
	// Zero backup hours and auto snapshot hours make the task helpers no-ops.
	env.app.cfg.AutoSnapshotHours = 0
	env.app.cfg.BackupHours = 0
	env.app.runAutoSnapshotMaintenance()
	env.app.runBackupMaintenance()
	env.app.runCleanupMaintenance()
}

func TestMaintenanceTasksAreSerialized(t *testing.T) {
	env := newTestEnv(t)
	env.app.maintenanceMu.Lock()
	done := make(chan struct{})
	go func() {
		env.app.runCleanupMaintenance()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("maintenance task should wait for the global maintenance mutex")
	case <-time.After(30 * time.Millisecond):
	}
	env.app.maintenanceMu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("maintenance task did not finish after mutex was released")
	}
}
