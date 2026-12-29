package app

import (
	"os"
	"path/filepath"
	"rpgmaker-online/internal/httpcache"
	"testing"
	"time"
)

func TestLocalFileETagChangesWhenContentReplacedWithSameMtimeAndSize(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "data.js")
	if err := os.WriteFile(p, []byte("aaaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldMod := time.Unix(1700000000, 0)
	if err := os.Chtimes(p, oldMod, oldMod); err != nil {
		t.Fatal(err)
	}
	st1, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if httpcache.FileChangeTime(st1).IsZero() {
		t.Skip("platform does not expose a file change time")
	}
	fs := newLocalGameFS(root, "")
	info1, err := fs.Stat(t.Context(), "data.js")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(p, []byte("bbbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, oldMod, oldMod); err != nil {
		t.Fatal(err)
	}
	info2, err := fs.Stat(t.Context(), "data.js")
	if err != nil {
		t.Fatal(err)
	}
	if info1.Size != info2.Size || !info1.ModTime.Equal(info2.ModTime) {
		t.Fatalf("test setup did not preserve size/mtime: %+v vs %+v", info1, info2)
	}
	if info1.ETag == info2.ETag {
		t.Fatalf("ETag %q did not change after content replacement", info1.ETag)
	}
}
