// Package singleflight coalesces concurrent calls with the same key into a
// single execution and shares its result with all waiters.
package singleflight

import "sync"

type call[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

// Group coalesces concurrent calls with the same key into one execution.
// Zero value is ready for use.
type Group[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

func (g *Group[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*call[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}
	c := &call[T]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()

	g.mu.Lock()
	if g.calls[key] == c {
		delete(g.calls, key)
	}
	g.mu.Unlock()
	c.wg.Done()
	return c.val, c.err
}
