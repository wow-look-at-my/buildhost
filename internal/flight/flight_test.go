package flight

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Callers that arrive while a call runs share it: the work runs once.
func TestGroupSharesOneCall(t *testing.T) {
	var g Group[int]
	var runs atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	results := make([]int, 8)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0] = g.Do("k", func() int {
			runs.Add(1)
			close(started)
			<-release
			return 42
		})
	}()
	<-started
	for i := 1; i < len(results); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = g.Do("k", func() int {
				runs.Add(1)
				return 0
			})
		}(i)
	}
	for g.Waiting("k") != len(results)-1 {
		runtime.Gosched()
	}
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), runs.Load())
	for _, r := range results {
		assert.Equal(t, 42, r)
	}
	assert.Equal(t, 0, g.Waiting("k"))
}

// A call that finished leaves nothing behind: the next caller runs again.
func TestGroupRunsAgainAfterACallEnds(t *testing.T) {
	var g Group[int]
	assert.Equal(t, 1, g.Do("k", func() int { return 1 }))
	assert.Equal(t, 2, g.Do("k", func() int { return 2 }))
}
