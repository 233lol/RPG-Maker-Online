package app

import (
	"sync"
	"time"
)

const (
	packProgressBatchInterval = 100 * time.Millisecond
	packProgressBatchFiles    = 50
)

// packProgressBatcher throttles per-entry pack progress callbacks before they
// reach a shared job/listener state. Report always remembers the latest values
// and Flush emits them at the end of a pack operation.
type packProgressBatcher struct {
	mu        sync.Mutex
	update    func(files int, bytes int64)
	interval  time.Duration
	maxFiles  int
	now       func() time.Time
	lastCall  time.Time
	lastFiles int
	hasCalled bool
	pending   bool
	files     int
	bytes     int64
}

func newPackProgressBatcher(update func(files int, bytes int64), interval time.Duration, maxFiles int) *packProgressBatcher {
	if interval <= 0 {
		interval = packProgressBatchInterval
	}
	if maxFiles <= 0 {
		maxFiles = packProgressBatchFiles
	}
	return &packProgressBatcher{
		update: update, interval: interval, maxFiles: maxFiles,
		now: time.Now,
	}
}

func (b *packProgressBatcher) Report(files int, bytes int64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.files, b.bytes = files, bytes
	now := b.now()
	if !b.hasCalled || files-b.lastFiles >= b.maxFiles || now.Sub(b.lastCall) >= b.interval {
		b.emitLocked(now)
		return
	}
	b.pending = true
}

func (b *packProgressBatcher) emitLocked(now time.Time) {
	b.pending = false
	b.hasCalled = true
	b.lastCall = now
	b.lastFiles = b.files
	if b.update != nil {
		b.update(b.files, b.bytes)
	}
}

func (b *packProgressBatcher) Flush() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pending {
		return
	}
	b.emitLocked(b.now())
}
