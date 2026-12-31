package app

import (
	"testing"
	"time"
)

func TestPackProgressBatcherThrottlesAndFlushes(t *testing.T) {
	var calls []int
	b := newPackProgressBatcher(func(files int, bytes int64) {
		calls = append(calls, files)
	}, time.Hour, 3)
	b.now = func() time.Time { return time.Unix(1700000000, 0) }
	b.Report(1, 10)
	b.Report(2, 20)
	b.Report(3, 30)
	b.Report(4, 40)
	b.Report(5, 50)
	b.Flush() // emits latest pending count
	b.Flush() // no duplicate flush
	want := []int{1, 4, 5}
	if len(calls) != len(want) {
		t.Fatalf("progress calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("progress calls = %v, want %v", calls, want)
		}
	}

	var timed []int
	tb := newPackProgressBatcher(func(files int, bytes int64) { timed = append(timed, files) }, time.Second, 1000)
	now := time.Unix(1700000000, 0)
	tb.now = func() time.Time { return now }
	tb.Report(1, 1)
	tb.Report(2, 2)
	now = now.Add(2 * time.Second)
	tb.Report(3, 3)
	if len(timed) != 2 || timed[0] != 1 || timed[1] != 3 {
		t.Fatalf("timed progress calls = %v, want [1 3]", timed)
	}

	var nilBatcher *packProgressBatcher
	nilBatcher.Report(1, 1)
	nilBatcher.Flush()
}
