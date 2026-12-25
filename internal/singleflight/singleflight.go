// Package singleflight coalesces concurrent calls with the same key into a
// single execution and shares its result with all waiters.
package singleflight

import "sync"

type call[T any] struct {
	wg       sync.WaitGroup
	val      T
	err      error
	panicked bool
	panicVal any
	waiters  int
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
		c.waiters++
		g.mu.Unlock()
		c.wg.Wait()
		if c.panicked {
			panic(c.panicVal)
		}
		return c.val, c.err
	}
	c := &call[T]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	func() {
		defer func() {
			if r := recover(); r != nil {
				c.panicked = true
				c.panicVal = r
			}
		}()
		c.val, c.err = fn()
	}()

	g.mu.Lock()
	if g.calls[key] == c {
		delete(g.calls, key)
	}
	g.mu.Unlock()
	c.wg.Done()
	if c.panicked {
		panic(c.panicVal)
	}
	return c.val, c.err
}
