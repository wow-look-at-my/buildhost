// Package scratch resolves the root for request-path temporary files.
//
// The data volume holds durable state only. Binary stripping, repackaging,
// site archives and the compressed-response cache all write beneath this
// root. The root is BUILDHOST_TEMP_DIR, or the buildhost directory under TMPDIR.
package scratch

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// CacheDirName is the subdirectory of the root holding cached compressed responses.
const CacheDirName = "buildhost-recompress"

// DefaultDirName is the directory under TMPDIR that is the default root.
const DefaultDirName = "buildhost"

var (
	mu   sync.RWMutex
	root string
)

// Configure sets the root and creates it. An empty dir means the default.
func Configure(dir string) error {
	mu.Lock()
	root = dir
	mu.Unlock()
	resolved := Root()
	info, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("scratch root %s: %w", resolved, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("scratch root %s is not a directory", resolved)
	}
	return nil
}

// Root returns the scratch root and creates it when it is missing. A root
// that cannot be created fails the first temporary file made in it.
func Root() string {
	mu.RLock()
	dir := root
	mu.RUnlock()
	if dir == "" {
		dir = filepath.Join(os.TempDir(), DefaultDirName)
	}
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// Dir returns Root joined with name, creating it when missing.
func Dir(name string) (string, error) {
	p := filepath.Join(Root(), name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", err
	}
	return p, nil
}
