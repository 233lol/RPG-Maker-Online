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

func TestGroupReleasesWaitersWhenCallPanics(t *testing.T) {
	var g Group[int]
	started := make(chan struct{})
	release := make(chan struct{})
	leaderPanic := make(chan any, 1)
	waiterPanic := make(chan any, 1)
	go func() {
		defer func() { leaderPanic <- recover() }()
		_, _ = g.Do("panic-key", func() (int, error) {
			close(started)
			<-release
			panic("boom")
		})
	}()
	<-started
	go func() {
		defer func() { waiterPanic <- recover() }()
		_, _ = g.Do("panic-key", func() (int, error) { return 1, nil })
	}()
	deadline := time.Now().Add(time.Second)
	for {
		g.mu.Lock()
		c := g.calls["panic-key"]
		joined := c != nil && c.waiters > 0
		g.mu.Unlock()
		if joined {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter did not join in-flight call")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	select {
	case r := <-leaderPanic:
		if r != "boom" {
			t.Fatalf("leader panic = %v, want boom", r)
		}
	case <-time.After(time.Second):
		t.Fatal("leader did not panic")
	}
	select {
	case r := <-waiterPanic:
		if r != "boom" {
			t.Fatalf("waiter panic = %v, want boom", r)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter deadlocked after leader panic")
	}
	// The key must be removed so later calls execute normally.
	v, err := g.Do("panic-key", func() (int, error) { return 5, nil })
	if err != nil || v != 5 {
		t.Fatalf("Do after panic = %d,%v, want 5,nil", v, err)
	}
}
