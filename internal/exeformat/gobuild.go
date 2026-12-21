// gobuild.go holds goBuildInfoMagic.

package exeformat

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// goBuildInfoMagic starts the build info header the Go linker writes into every Go binary. debug/buildinfo reads the same layout.
var goBuildInfoMagic = []byte("\xff Go buildinf:")

const (
	// goBuildInfoInline is the flag bit that says the version string follows the header, not a pointer to it.
	goBuildInfoInline = 0x2
	// goBuildInfoHeader is the header size before the inline version string.
	goBuildInfoHeader = 32
	// goVersionMax bounds the version string the scanner keeps.
	goVersionMax = 256
	// goBuildInfoCapture is how many bytes from the magic the scanner keeps.
	goBuildInfoCapture = goBuildInfoHeader + binary.MaxVarintLen64 + goVersionMax
	// goBuildInfoCandidates bounds how many magic hits the scanner keeps.
	goBuildInfoCandidates = 8
)

var wasmMagic = []byte("\x00asm")

// IsWasm reports whether the leading bytes are a WebAssembly module.
func IsWasm(head []byte) bool {
	return bytes.HasPrefix(head, wasmMagic)
}

// GoBuild is what a scan found about a Go build info header.
type GoBuild struct {
	// Found is true when the bytes hold a Go build info header.
	Found bool
	// Version is the Go version in the header. "" means the scan could not read it.
	Version string
}

// ToolchainBuilt reports whether a Go binary is a go-toolchain build: an APE or
// a wasm module, with a Go version of the cosmo fork.
func ToolchainBuilt(head []byte, gb GoBuild) bool {
	if Detect(head) != APE && !IsWasm(head) {
		return false
	}
	return strings.Contains(gb.Version, "-cosmo")
}

// GoScanner is an io.Writer that looks for a Go build info header in the
// bytes written to it. A magic split across writes still matches.
type GoScanner struct {
	// tail holds the last bytes of the stream that can start a magic.
	tail []byte
	// open holds the captures that still need bytes.
	open []*[]byte
	// all holds every capture, in stream order.
	all []*[]byte
}

func (s *GoScanner) Write(p []byte) (int, error) {
	for _, c := range s.open {
		*c = append(*c, p[:min(goBuildInfoCapture-len(*c), len(p))]...)
	}
	s.prune()

	// Search the carried tail and this write as one window, so a magic split at the boundary matches.
	window := append(s.tail, p...)
	start := 0
	for len(s.all) < goBuildInfoCandidates {
		i := bytes.Index(window[start:], goBuildInfoMagic)
		if i < 0 {
			break
		}
		at := start + i
		c := make([]byte, 0, goBuildInfoCapture)
		c = append(c, window[at:min(at+goBuildInfoCapture, len(window))]...)
		s.all = append(s.all, &c)
		s.open = append(s.open, &c)
		start = at + 1
	}
	s.prune()

	keep := len(goBuildInfoMagic) - 1
	if len(window) > keep {
		window = window[len(window)-keep:]
	}
	s.tail = append(s.tail[:0], window...)
	return len(p), nil
}

func (s *GoScanner) prune() {
	open := s.open[:0]
	for _, c := range s.open {
		if len(*c) < goBuildInfoCapture {
			open = append(open, c)
		}
	}
	s.open = open
}

// Result answers what the bytes written so far say. The version comes from
// the first header that holds a readable one.
func (s *GoScanner) Result() GoBuild {
	if len(s.all) == 0 {
		return GoBuild{}
	}
	for _, c := range s.all {
		if v := goVersion(*c); v != "" {
			return GoBuild{Found: true, Version: v}
		}
	}
	return GoBuild{Found: true}
}

// ScanGo reads a Go build info header from a whole file.
func ScanGo(b []byte) GoBuild {
	var s GoScanner
	_, _ = s.Write(b)
	return s.Result()
}

// goVersion reads the inline version string of a header, or "".
func goVersion(h []byte) string {
	flagsOff := len(goBuildInfoMagic) + 1
	if len(h) <= flagsOff || h[flagsOff]&goBuildInfoInline == 0 || len(h) < goBuildInfoHeader {
		return ""
	}
	n, w := binary.Uvarint(h[goBuildInfoHeader:])
	if w <= 0 || n == 0 || n > goVersionMax {
		return ""
	}
	rest := h[goBuildInfoHeader+w:]
	if uint64(len(rest)) < n {
		return ""
	}
	v := string(rest[:n])
	if !strings.HasPrefix(v, "go") && !strings.HasPrefix(v, "devel") {
		return ""
	}
	return v
}
