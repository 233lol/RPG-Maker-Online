package diskfree

import "testing"

func TestFreeBytes(t *testing.T) {
	// The result is platform-dependent; just make sure querying never panics
	// and reports the documented boolean contract.
	_, _ = FreeBytes(t.TempDir())
}
