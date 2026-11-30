// Package flight joins concurrent calls that do the same work. A caller that
// arrives while a call for its key runs waits for that call and gets its result.
package flight

import "sync"

// Group runs one call per key at a time.
type Group[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

type call[T any] struct {
	done    chan struct{}
	res     T
	waiters int
}

// Do runs fn for key, or waits for the call for key that already runs.
func (g *Group[T]) Do(key string, fn func() T) T {
	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		c.waiters++
		g.mu.Unlock()
		<-c.done
		return c.res
	}
	c := &call[T]{done: make(chan struct{})}
	if g.calls == nil {
		g.calls = map[string]*call[T]{}
	}
	g.calls[key] = c
	g.mu.Unlock()

	c.res = fn()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	close(c.done)
	return c.res
}

// Waiting reports how many callers wait for the running call for key.
func (g *Group[T]) Waiting(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.calls[key]; ok {
		return c.waiters
	}
	return 0
}
