package repackage

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDebServiceUnit_ExecStartArgs(t *testing.T) {
	t.Serial()
	cases := []struct {
		args []string
		want string
	}{
		{nil, "ExecStart=/usr/bin/app\n"},
		{[]string{}, "ExecStart=/usr/bin/app\n"},
		{[]string{"serve"}, `ExecStart=/usr/bin/app "serve"` + "\n"},
		{[]string{"--config", "/a b"}, `ExecStart=/usr/bin/app "--config" "/a b"` + "\n"},
		{[]string{`say "hi"`, `C:\x`}, `ExecStart=/usr/bin/app "say \"hi\"" "C:\\x"` + "\n"},
		{[]string{"100%", "$HOME", "${X}", "%n", ";"}, `ExecStart=/usr/bin/app "100%%" "$$HOME" "$${X}" "%%n" ";"` + "\n"},
	}
	for _, c := range cases {
		unit, err := DebServiceUnit("app", "d", c.args)
		require.NoError(t, err)
		assert.Contains(t, unit, "\n"+c.want, "args %q", c.args)
	}
}

func TestDebServiceUnit_RefusesInvalidArg(t *testing.T) {
	t.Serial()
	for _, args := range [][]string{{""}, {"a\nb"}, {"a\x00b"}, {"\tx"}} {
		_, err := DebServiceUnit("app", "d", args)
		assert.Error(t, err, "args %q", args)
	}
}

func TestDebRepackage_ServiceUnitCarriesArgs(t *testing.T) {
	t.Serial()
	input := makeInput()
	input.Project.CreateService = true
	input.Project.ServiceArgs = []string{"serve", "--config", "/etc/a b.xml"}

	output, err := (&Deb{}).Repackage(context.Background(), input)
	require.NoError(t, err)
	data, err := io.ReadAll(output.Reader)
	require.NoError(t, err)
	require.NoError(t, output.Reader.Close())

	unit := tarGzEntries(t, readArMembers(t, data)["data.tar.gz"])["./usr/lib/systemd/user/testapp.service"]
	assert.Contains(t, unit, "\nExecStart=/usr/bin/testapp \"serve\" \"--config\" \"/etc/a b.xml\"\n")
}

func TestRenderBrewFormula_ServiceArgs(t *testing.T) {
	t.Serial()
	f := baseFormula(BrewResource{OS: "linux", Arch: "intel", URL: "https://dl.example/x", SHA256: strings.Repeat("aa", 32)})
	f.Service = true
	f.ServiceArgs = []string{"serve", "--config", "/a b", `q"uo\te`, "#{system('x')}", "100%"}
	body := renderFormula(t, f)
	assert.Contains(t, body, `    run [opt_bin/"mytool", "serve", "--config", "/a b", "q\"uo\\te", "\#{system('x')}", "100%"]`+"\n")

	f.ServiceArgs = nil
	assert.Contains(t, renderFormula(t, f), `    run [opt_bin/"mytool"]`+"\n", "no args keeps the plain run line")
}

func TestRenderBrewFormula_RefusesInvalidServiceArg(t *testing.T) {
	t.Serial()
	f := baseFormula(BrewResource{OS: "linux", Arch: "intel", URL: "https://dl.example/x", SHA256: strings.Repeat("aa", 32)})
	f.Service = true
	f.ServiceArgs = []string{"a\nb"}
	_, err := RenderBrewFormula(f)
	assert.Error(t, err)
}
