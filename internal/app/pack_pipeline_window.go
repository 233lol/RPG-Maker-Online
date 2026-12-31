package app

import (
	"context"
	"math"
	"runtime"
	"sync"
)

const (
	maxAutoPackPrefetchWorkers = 8
	packPendingItemsPerWorker  = 4
	packPendingMaxItems        = 64
	packPendingMaxBytes        = 256 << 20
)

// packPendingWindowLimits returns the bounds for fetched-but-not-yet-written
// pipeline items. The window grows beyond the worker count when files are
// small so a slow head entry cannot stall the workers after only one file per
// worker has been prefetched, while the byte budget keeps peak memory at the
// same worst-case bound as a full worker set of maxFile-sized entries.
func packPendingWindowLimits(workers int, maxFile int64) (maxItems int, maxBytes int64) {
	if workers < 1 {
		workers = 1
	}
	if maxFile <= 0 {
		maxFile = 1
	}
	maxItems = workers * packPendingItemsPerWorker
	if maxItems < 1 {
		maxItems = 1
	}
	if maxItems > packPendingMaxItems {
		maxItems = packPendingMaxItems
	}
	if maxFile > math.MaxInt64/int64(workers) {
		maxBytes = math.MaxInt64
	} else {
		maxBytes = int64(workers) * maxFile
	}
	if maxBytes > packPendingMaxBytes {
		maxBytes = packPendingMaxBytes
	}
	if maxBytes < maxFile {
		maxBytes = maxFile
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	return maxItems, maxBytes
}

// packPendingItemWeight estimates the memory held by one pending item. Files
// larger than maxFile are streamed by the writer rather than buffered by a
// worker, so they only need a nominal slot while waiting for their turn.
func packPendingItemWeight(size int64, sizeKnown bool, maxFile int64) int64 {
	if !sizeKnown {
		if maxFile > 0 {
			return maxFile
		}
		return 1
	}
	if size > maxFile {
		return 1
	}
	if size <= 0 {
		return 1
	}
	return size
}

// packWindow is a small context-aware weighted window. acquire reserves one
// item and weight bytes; release frees both after the ordered writer commits
// the item.
type packWindow struct {
	maxItems int
	maxBytes int64

	mu     sync.Mutex
	items  int
	bytes  int64
	notify chan struct{}
}

func newPackWindow(maxItems int, maxBytes int64) *packWindow {
	if maxItems < 1 {
		maxItems = 1
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	return &packWindow{maxItems: maxItems, maxBytes: maxBytes, notify: make(chan struct{})}
}

func (w *packWindow) acquire(ctx context.Context, weight int64) error {
	if weight < 1 {
		weight = 1
	}
	if weight > w.maxBytes {
		weight = w.maxBytes
	}
	for {
		w.mu.Lock()
		if w.items < w.maxItems && w.bytes+weight <= w.maxBytes {
			w.items++
			w.bytes += weight
			w.mu.Unlock()
			return nil
		}
		wait := w.notify
		w.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (w *packWindow) release(weight int64) {
	if weight < 1 {
		weight = 1
	}
	if weight > w.maxBytes {
		weight = w.maxBytes
	}
	w.mu.Lock()
	if w.items > 0 {
		w.items--
	}
	w.bytes -= weight
	if w.bytes < 0 {
		w.bytes = 0
	}
	close(w.notify)
	w.notify = make(chan struct{})
	w.mu.Unlock()
}

// resolvePackPrefetchWorkers turns the configured worker count (0 = auto) into
// the effective worker count. Auto mode follows GOMAXPROCS, caps concurrency
// for large entries to keep memory/CPU pressure bounded, and never runs more
// workers than there are files.
func resolvePackPrefetchWorkers(configured, fileCount int, maxFile, avgSize int64, sizeKnown bool) int {
	procs := runtime.GOMAXPROCS(0)
	return resolvePackPrefetchWorkersFor(configured, fileCount, maxFile, avgSize, sizeKnown, procs)
}

func resolvePackPrefetchWorkersFor(configured, fileCount int, maxFile, avgSize int64, sizeKnown bool, procs int) int {
	workers := configured
	if workers <= 0 {
		if procs < 1 {
			procs = 1
		}
		workers = procs
		if workers > maxAutoPackPrefetchWorkers {
			workers = maxAutoPackPrefetchWorkers
		}
		if sizeKnown && maxFile > 0 && avgSize > 0 {
			switch {
			case avgSize >= maxFile/2:
				if workers > 2 {
					workers = 2
				}
			case avgSize >= maxFile/4:
				if workers > 4 {
					workers = 4
				}
			}
		}
	}
	if workers > 32 {
		workers = 32
	}
	if fileCount > 0 && workers > fileCount {
		workers = fileCount
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

func pipelineAverageSmallSize(sizes []int64, known []bool, maxFile int64) (avg int64, anyKnown bool) {
	var total int64
	var count int
	for i, size := range sizes {
		if known != nil && !known[i] {
			continue
		}
		if size < 0 || (maxFile > 0 && size > maxFile) {
			continue
		}
		total += size
		count++
		anyKnown = true
	}
	if count > 0 {
		avg = total / int64(count)
	}
	return avg, anyKnown
}
