// Package pkgfail holds the packages a registry index left out because they
// failed to build. The admin dashboard shows each until it builds again.
package pkgfail

import (
	"sort"
	"sync"
	"time"
)

// Failure is one package that an index left out.
type Failure struct {
	// Index names the index: "apt" or "brew".
	Index   string    `json:"index"`
	Project string    `json:"project"`
	// Target names the platform, when the index builds one package per platform.
	Target  string    `json:"target,omitempty"`
	Version string    `json:"version"`
	Error   string    `json:"error"`
	Since   time.Time `json:"since"`
	Last    time.Time `json:"last"`
	Count   int       `json:"count"`
}

var (
	mu       sync.Mutex
	failures = map[string]*Failure{}
)

func key(index, project, target string) string { return index + "\x00" + project + "\x00" + target }

// Record notes that index left project out because of err.
func Record(index, project, target, version string, err error) {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	f := failures[key(index, project, target)]
	if f == nil {
		f = &Failure{Index: index, Project: project, Target: target, Since: now}
		failures[key(index, project, target)] = f
	}
	f.Version = version
	f.Error = err.Error()
	f.Last = now
	f.Count++
}

// Clear removes the record of project in index. A build that succeeds calls it.
func Clear(index, project, target string) {
	mu.Lock()
	delete(failures, key(index, project, target))
	mu.Unlock()
}

// List returns every recorded failure, by index and then project.
func List() []Failure {
	mu.Lock()
	out := make([]Failure, 0, len(failures))
	for _, f := range failures {
		out = append(out, *f)
	}
	mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Index != out[j].Index {
			return out[i].Index < out[j].Index
		}
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Target < out[j].Target
	})
	return out
}

// Reset drops every record. Tests call it.
func Reset() {
	mu.Lock()
	failures = map[string]*Failure{}
	mu.Unlock()
}
