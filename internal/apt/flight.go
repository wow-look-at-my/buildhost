// flight.go joins concurrent deb digest generations of one input set.

package apt

import "sync"

type digestResult struct {
	size int64
	sum  string
	err  error
}

// digestFlights runs one generation per key at a time. A caller that arrives
// while one runs waits for it and gets its result.
type digestFlights struct {
	mu    sync.Mutex
	calls map[string]*digestCall
}

type digestCall struct {
	done    chan struct{}
	res     digestResult
	waiters int
}

func (f *digestFlights) do(key string, fn func() digestResult) digestResult {
	f.mu.Lock()
	if c, ok := f.calls[key]; ok {
		c.waiters++
		f.mu.Unlock()
		<-c.done
		return c.res
	}
	c := &digestCall{done: make(chan struct{})}
	if f.calls == nil {
		f.calls = map[string]*digestCall{}
	}
	f.calls[key] = c
	f.mu.Unlock()

	c.res = fn()

	f.mu.Lock()
	delete(f.calls, key)
	f.mu.Unlock()
	close(c.done)
	return c.res
}
