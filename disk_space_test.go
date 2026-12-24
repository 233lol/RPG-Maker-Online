package main

import (
	"math"
	"testing"

	"rpgmaker-online/internal/diskfree"
)

func TestEnsureDiskSpace(t *testing.T) {
	dir := t.TempDir()
	if _, ok := diskfree.FreeBytes(dir); !ok {
		t.Skip("free disk space is not available on this platform")
	}
	if err := ensureDiskSpace(dir, 1); err != nil {
		t.Fatalf("small disk requirement failed: %v", err)
	}
	if err := ensureDiskSpace(dir, math.MaxInt64/2); err == nil {
		t.Fatal("huge disk requirement should fail")
	}
	if err := ensureDiskSpace(dir, 0); err != nil {
		t.Fatalf("zero requirement failed: %v", err)
	}
}
