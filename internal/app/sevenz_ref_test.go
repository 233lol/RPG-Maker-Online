package app

import "testing"

type countingCloser struct{ closed int }

func (c *countingCloser) Close() error {
	c.closed++
	return nil
}

func TestSevenzipArchiveClosesOnlyAfterLastReference(t *testing.T) {
	closer := &countingCloser{}
	archive := &sevenzipArchive{closer: closer, refs: 1} // cache-owned reference
	if !archive.acquire() {
		t.Fatal("acquire on live archive failed")
	}
	if err := archive.release(); err != nil {
		t.Fatal(err)
	}
	if closer.closed != 0 {
		t.Fatalf("archive closed while reader still holds a reference (closes=%d)", closer.closed)
	}
	if err := archive.release(); err != nil {
		t.Fatal(err)
	}
	if closer.closed != 1 {
		t.Fatalf("archive closes = %d, want 1 after final release", closer.closed)
	}
	if archive.acquire() {
		t.Fatal("acquire succeeded after archive was closed")
	}
	// Releasing extra references must be harmless.
	_ = archive.release()
	if closer.closed != 1 {
		t.Fatalf("extra release closed archive again: %d", closer.closed)
	}
}
