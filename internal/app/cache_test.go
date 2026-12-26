package app

import (
	"testing"
)

func TestAppCacheStatsAndClear(t *testing.T) {
	env := newTestEnv(t)
	env.app.putCachedSummary("test-key", SaveSummary{Kind: "slot"})
	if got, ok := env.app.getCachedSummary("test-key"); !ok || got.Kind != "slot" {
		t.Fatalf("cached summary = %+v, %v", got, ok)
	}
	stats := env.app.cacheStats()
	if stats.Summary.Entries != 1 || stats.Summary.Hits != 1 {
		t.Fatalf("cache stats = %+v", stats)
	}
	if stats.Pack == nil {
		t.Fatal("pack cache stats missing")
	}
	_ = stats.Pack.Decoders
	if stats.Pack.Indexes.Entries < 0 || stats.Pack.Files.Entries < 0 {
		t.Fatalf("unexpected pack cache stats: %+v", stats.Pack)
	}
	env.app.clearCaches()
	if stats := env.app.cacheStats(); stats.Summary.Entries != 0 || stats.Boot.Entries != 0 {
		t.Fatalf("cleared cache stats = %+v", stats)
	}
}
