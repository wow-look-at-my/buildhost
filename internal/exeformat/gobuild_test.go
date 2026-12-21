package exeformat

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goHeader builds a Go build info header with an inline version string.
func goHeader(version string) []byte {
	h := make([]byte, goBuildInfoHeader)
	copy(h, goBuildInfoMagic)
	h[len(goBuildInfoMagic)] = 8
	h[len(goBuildInfoMagic)+1] = goBuildInfoInline
	h = binary.AppendUvarint(h, uint64(len(version)))
	h = append(h, version...)
	return binary.AppendUvarint(h, 0)
}

// oldGoHeader builds a header of the pointer layout, with no inline version.
func oldGoHeader() []byte {
	h := make([]byte, goBuildInfoHeader)
	copy(h, goBuildInfoMagic)
	h[len(goBuildInfoMagic)] = 8
	return h
}

func file(prefix string, header []byte) []byte {
	b := append([]byte(prefix), make([]byte, 1000)...)
	b = append(b, header...)
	return append(b, make([]byte, 500)...)
}

const (
	stockVersion = "go1.24.2"
	forkVersion  = "go1.27.0-cosmo.r999"
)

func TestScanGo(t *testing.T) {
	t.Serial()
	for name, tc := range map[string]struct {
		file []byte
		want GoBuild
	}{
		"stock elf":   {file("\x7fELF\x02\x01", goHeader(stockVersion)), GoBuild{Found: true, Version: stockVersion}},
		"fork ape":    {file("MZqFpD", goHeader(forkVersion)), GoBuild{Found: true, Version: forkVersion}},
		"fork wasm":   {file("\x00asm\x01\x00\x00\x00", goHeader(forkVersion)), GoBuild{Found: true, Version: forkVersion}},
		"no header":   {file("\x7fELF\x02\x01", nil), GoBuild{}},
		"old layout":  {file("\x7fELF\x02\x01", oldGoHeader()), GoBuild{Found: true}},
		"truncated":   {append([]byte("\x7fELF"), goHeader(stockVersion)[:goBuildInfoHeader+2]...), GoBuild{Found: true}},
		"bad version": {file("\x7fELF", goHeader("not a version")), GoBuild{Found: true}},
		"literal then header": {
			file("\x7fELF", append(append([]byte{}, goBuildInfoMagic...), goHeader(stockVersion)...)),
			GoBuild{Found: true, Version: stockVersion},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, ScanGo(tc.file))
		})
	}
}

func TestGoScannerSplitWrites(t *testing.T) {
	t.Serial()
	b := file("\x7fELF", goHeader(stockVersion))
	magicAt := 4 + 1000
	for cut := magicAt; cut <= magicAt+goBuildInfoHeader+4; cut++ {
		var s GoScanner
		_, err := s.Write(b[:cut])
		require.NoError(t, err)
		_, err = s.Write(b[cut:])
		require.NoError(t, err)
		assert.Equal(t, GoBuild{Found: true, Version: stockVersion}, s.Result(), "cut at %d", cut)
	}
}

func TestGoScannerByteAtATime(t *testing.T) {
	t.Serial()
	b := file("MZqFpD", goHeader(forkVersion))
	var s GoScanner
	for i := range b {
		n, err := s.Write(b[i : i+1])
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}
	assert.Equal(t, GoBuild{Found: true, Version: forkVersion}, s.Result())
}

func TestToolchainBuilt(t *testing.T) {
	t.Serial()
	fork := GoBuild{Found: true, Version: forkVersion}
	stock := GoBuild{Found: true, Version: stockVersion}
	unknown := GoBuild{Found: true}
	assert.True(t, ToolchainBuilt([]byte("MZqFpD"), fork))
	assert.True(t, ToolchainBuilt([]byte("\x00asm\x01"), fork))
	assert.False(t, ToolchainBuilt([]byte("\x7fELF"), fork), "a fork build that is not an APE")
	assert.False(t, ToolchainBuilt([]byte("MZqFpD"), stock))
	assert.False(t, ToolchainBuilt([]byte("\x00asm"), stock))
	assert.False(t, ToolchainBuilt([]byte("MZqFpD"), unknown))
	assert.True(t, IsWasm([]byte("\x00asm")))
	assert.False(t, IsWasm([]byte("\x00as")))
}
