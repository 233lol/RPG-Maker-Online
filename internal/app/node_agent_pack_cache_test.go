package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNodePackCacheEvictionKeepsFittingOlderFiles(t *testing.T) {
	dir := t.TempDir()
	agent := newNodeAgent(nodeAgentConfig{CacheDir: dir, CacheMaxMB: 1, CacheTTLHours: 24})
	now := time.Now()
	write := func(name string, size int, age time.Duration) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(int64(size)); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	newest := write("newest.rmopk", 700<<10, time.Hour)
	middle := write("middle.rmopk", 600<<10, 2*time.Hour)
	oldest := write("oldest.rmopk", 100<<10, 3*time.Hour)
	agent.cleanupPackCache()
	if _, err := os.Stat(newest); err != nil {
		t.Fatalf("newest file removed: %v", err)
	}
	if _, err := os.Stat(middle); !os.IsNotExist(err) {
		t.Fatalf("middle file should be evicted, err=%v", err)
	}
	if _, err := os.Stat(oldest); err != nil {
		t.Fatalf("older fitting file was over-evicted: %v", err)
	}
}
