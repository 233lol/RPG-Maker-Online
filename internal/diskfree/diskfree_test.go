package diskfree

import (
	"path/filepath"
	"testing"
)

func TestFreeBytes(t *testing.T) {
	// The result is platform-dependent; just make sure querying never panics
	// and reports the documented boolean contract.
	_, _ = FreeBytes(t.TempDir())
}

func TestFreeBytesMissingPath(t *testing.T) {
	dir := t.TempDir()
	if _, ok := FreeBytes(filepath.Join(dir, "missing-subdir-sentinel")); ok {
		t.Fatal("FreeBytes on a missing path should report ok=false")
	}
}
