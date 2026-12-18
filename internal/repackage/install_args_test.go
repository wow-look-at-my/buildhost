package repackage

import _ "embed"

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

//go:embed testdata/gmux-postinst.sh
var gmuxPostinst string

//go:embed testdata/gmux-prerm.sh
var gmuxPrerm string

//go:embed testdata/gmux-service-postinst.sh
var gmuxServicePostinst string

//go:embed testdata/gmux-service-prerm.sh
var gmuxServicePrerm string

// debControlEntries builds the deb of input and returns the entries of its control member.
func debControlEntries(t *testing.T, input Input) map[string]string {
	t.Helper()
	output, err := (&Deb{}).Repackage(context.Background(), input)
	require.NoError(t, err)
	data, err := io.ReadAll(output.Reader)
	require.NoError(t, err)
	require.NoError(t, output.Reader.Close())
	return tarGzEntries(t, readArMembers(t, data)["control.tar.gz"])
}

func gmuxInput() Input {
	input := makeInput()
	input.Project.Name = "gmux"
	input.Project.InstallArgs = db.ArgList{"server", "shield", "--system"}
	input.Project.RemoveArgs = db.ArgList{"server", "shield", "--remove"}
	return input
}

func TestDebRepackage_InstallRemoveArgsScripts(t *testing.T) {
	t.Serial()
	control := debControlEntries(t, gmuxInput())
	assert.Equal(t, gmuxPostinst, control["./postinst"])
	assert.Equal(t, gmuxPrerm, control["./prerm"])
}

// A project with both create_service and the hooks gets one postinst and one prerm that do both jobs.
func TestDebRepackage_InstallArgsWithService(t *testing.T) {
	t.Serial()
	input := gmuxInput()
	input.Project.CreateService = true
	control := debControlEntries(t, input)
	assert.Equal(t, gmuxPostinst+gmuxServicePostinst, control["./postinst"])
	assert.Equal(t, debScriptHeader+gmuxServicePrerm+strings.TrimPrefix(gmuxPrerm, debScriptHeader), control["./prerm"])

	input = gmuxInput()
	input.Project.CreateService = true
	input.Project.InstallArgs, input.Project.RemoveArgs = nil, nil
	control = debControlEntries(t, input)
	assert.Equal(t, debScriptHeader+gmuxServicePostinst, control["./postinst"], "a service alone keeps its scripts")
	assert.Equal(t, debScriptHeader+gmuxServicePrerm, control["./prerm"], "a service alone keeps its scripts")
}

func TestDebRepackage_OnlyInstallArgsShipsNoPrerm(t *testing.T) {
	t.Serial()
	input := gmuxInput()
	input.Project.RemoveArgs = nil
	control := debControlEntries(t, input)
	assert.Equal(t, gmuxPostinst, control["./postinst"])
	_, ok := control["./prerm"]
	assert.False(t, ok, "got: %v", keysOf(control))
}

func TestDebRepackage_NoArgsNoMaintainerScripts(t *testing.T) {
	t.Serial()
	control := debControlEntries(t, makeInput())
	assert.Equal(t, []string{"./control"}, keysOf(control))
}

// Only the binary kind installs /usr/bin/<pkg>, so another kind runs no hook.
func TestDebRepackage_InstallArgsNonBinaryKind(t *testing.T) {
	t.Serial()
	input := gmuxInput()
	input.Artifact.Kind = db.KindArchive
	control := debControlEntries(t, input)
	assert.Equal(t, []string{"./control"}, keysOf(control))
}

func TestDebRepackage_RefusesInvalidInstallArg(t *testing.T) {
	t.Serial()
	input := gmuxInput()
	input.Project.RemoveArgs = db.ArgList{"a\nb"}
	_, err := (&Deb{}).Repackage(context.Background(), input)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remove_args[0]")
}

// runHook runs script with sh after it points /usr/bin/<pkg> at bin.
func runHook(t *testing.T, script, pkg, bin, when string) (stderr string, err error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", strings.ReplaceAll(script, "/usr/bin/"+pkg+" '", bin+" '"), "sh", when)
	var buf bytes.Buffer
	cmd.Stderr = &buf
	err = cmd.Run()
	return buf.String(), err
}

// Each argument reaches the binary as one word, whatever shell characters it holds.
func TestDebHook_QuotesEachArgument(t *testing.T) {
	t.Serial()
	args := []string{"it's", "a b", "$HOME", "`id`", `"q"`, `back\slash`, "*", "{{when}}"}
	postinst, _, err := debMaintainerScripts("app", false, args, nil)
	require.NoError(t, err)
	assert.Contains(t, postinst, `/usr/bin/app 'it'\''s' 'a b' '$HOME' '`+"`id`"+`' '"q"' 'back\slash' '*' '{{when}}' || status=$?`)

	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "app")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+shellQuote(out)+"\n"), 0o755))

	stderr, err := runHook(t, postinst, "app", bin, "configure")
	require.NoError(t, err, stderr)
	got, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, strings.Join(args, "\n")+"\n", string(got))
}

// A hook that fails prints one line and the script still exits 0, so dpkg goes on.
func TestDebHook_FailureDoesNotFailDpkg(t *testing.T) {
	t.Serial()
	input := gmuxInput()
	postinst, prerm, err := debMaintainerScripts("gmux", true, input.Project.InstallArgs, input.Project.RemoveArgs)
	require.NoError(t, err)

	dir := t.TempDir()
	bin := filepath.Join(dir, "gmux")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 3\n"), 0o755))

	stderr, err := runHook(t, postinst, "gmux", bin, "configure")
	require.NoError(t, err, "a failed hook must not fail the postinst")
	assert.Equal(t, "gmux postinst: /usr/bin/gmux server shield --system failed with exit status 3; dpkg goes on\n", stderr)

	stderr, err = runHook(t, prerm, "gmux", bin, "remove")
	require.NoError(t, err, "a failed hook must not fail the prerm")
	assert.Equal(t, "gmux prerm: /usr/bin/gmux server shield --remove failed with exit status 3; dpkg goes on\n", stderr)

	stderr, err = runHook(t, prerm, "gmux", bin, "upgrade")
	require.NoError(t, err)
	assert.Empty(t, stderr, "the prerm runs the hook on remove only")
	stderr, err = runHook(t, postinst, "gmux", bin, "abort-upgrade")
	require.NoError(t, err)
	assert.Empty(t, stderr, "the postinst runs the hook on configure only")
}
