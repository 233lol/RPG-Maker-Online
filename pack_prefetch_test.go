package main

import (
	"testing"
)

func TestPackPrefetchConfig(t *testing.T) {
	cfg := Config{}
	if got := cfg.packPrefetchWorkers(); got != defaultPackPrefetchWorkers {
		t.Fatalf("default workers = %d", got)
	}
	if got := cfg.packPrefetchMaxFile(); got != defaultPackPrefetchMaxFile {
		t.Fatalf("default max file = %d", got)
	}
	if got := (Config{PackPrefetchWorkers: 2}).packPrefetchWorkers(); got != 2 {
		t.Fatalf("configured workers = %d", got)
	}
	if got := (Config{PackPrefetchWorkers: 100}).packPrefetchWorkers(); got != 32 {
		t.Fatalf("clamped workers = %d", got)
	}
	if got := (Config{PackPrefetchMaxMB: 16}).packPrefetchMaxFile(); got != 16<<20 {
		t.Fatalf("configured max file = %d", got)
	}
	if got := (Config{PackPrefetchMaxMB: 1000}).packPrefetchMaxFile(); got != 256<<20 {
		t.Fatalf("clamped max file = %d", got)
	}
}
