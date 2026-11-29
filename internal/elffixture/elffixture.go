// Package elffixture compiles a real Linux executable for a test. The strip
// and pack code refuses a synthetic ELF, so a test of them needs a real one.
package elffixture

import (
	"fmt"
	"github.com/wow-look-at-my/go-containers/set"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Build compiles a linux/amd64 executable that prints line, and returns its path.
//
// The go command that runs the tests can be one that builds no Linux
// executable. Otherwise, the go command can be one that go.mod sends to fetch
// a newer release. So the build runs outside the module. That build is with
// each go command on PATH in turn, and with none of the Go variables of the
// test run.
//
// A CI run that cannot build the fixture fails. A skip there reads as a pass
// and leaves every ELF test unrun.
func Build(t testing.TB, line string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	program := fmt.Sprintf("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(%q) }\n", line)
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatalf("write the fixture source: %v", err)
	}
	out := filepath.Join(dir, "fixture")

	var failures []string
	for _, gocmd := range goCommands() {
		cmd := exec.Command(gocmd, "build", "-o", out, "main.go")
		cmd.Dir = dir
		cmd.Env = buildEnv()
		b, err := cmd.CombinedOutput()
		if err == nil && isELF(out) {
			return out
		}
		os.Remove(out)
		failures = append(failures, fmt.Sprintf("%s: %v: %s", gocmd, err, firstLine(b)))
	}
	reason := "no go command on PATH"
	if len(failures) > 0 {
		reason = strings.Join(failures, "; ")
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("cannot build an ELF fixture, and a CI run must not skip the tests that need one: %s", reason)
	}
	t.Skipf("cannot build an ELF fixture: %s", reason)
	return ""
}

// Bytes is Build, read into memory.
func Bytes(t testing.TB, line string) []byte {
	t.Helper()
	data, err := os.ReadFile(Build(t, line))
	if err != nil {
		t.Fatalf("read the fixture: %v", err)
	}
	return data
}

// goCommands lists each go command on PATH, without a duplicate.
func goCommands() []string {
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	var found []string
	seen := set.New[string]()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		if real, err := filepath.EvalSymlinks(path); err == nil {
			if seen.Contains(real) {
				continue
			}
			seen.Add(real)
		}
		found = append(found, path)
	}
	return found
}

// buildEnv is the environment of the test run without its Go variables, plus
// the target. GOTOOLCHAIN=local keeps the go command from a download.
func buildEnv() []string {
	env := make([]string, 0, len(os.Environ())+5)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GO") || strings.HasPrefix(kv, "CGO_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local")
}

func isELF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := f.Read(magic); err != nil {
		return false
	}
	return string(magic) == "\x7fELF"
}

func firstLine(b []byte) string {
	line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return line
}
