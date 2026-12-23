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
}
