package singleflight

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGroupCoalescesConcurrentCalls(t *testing.T) {
	var g Group[int]
	var calls atomic.Int32
	start := make(chan struct{})
	results := make(chan int, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			v, err := g.Do("key", func() (int, error) {
				calls.Add(1)
				time.Sleep(10 * time.Millisecond)
				return 42, nil
			})
			if err != nil {
				t.Errorf("Do err = %v", err)
				return
			}
			results <- v
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for v := range results {
		if v != 42 {
			t.Fatalf("result = %d, want 42", v)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fn called %d times, want 1", got)
	}

	// A later call runs again after the in-flight call completed.
	v, err := g.Do("key", func() (int, error) { return 7, nil })
	if err != nil || v != 7 {
		t.Fatalf("sequential Do = %d,%v", v, err)
	}
}
