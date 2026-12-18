package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateInstallRemoveArgs_NameTheField(t *testing.T) {
	t.Serial()
	assert.NoError(t, ValidateInstallArgs([]string{"server", "shield", "--system"}))
	assert.NoError(t, ValidateRemoveArgs(nil))

	err := ValidateInstallArgs([]string{"server", "a\nb"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "install_args[1]")
	err = ValidateRemoveArgs([]string{""})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "remove_args[0]")
	err = ValidateServiceArgs([]string{"\x00"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service_args[0]")
}

func TestInstallRemoveArgs_StoreAndJSON(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := &Project{Name: "hooked", Versioning: VersioningAuto}
	require.NoError(t, d.CreateProject(ctx, p))

	got, err := d.GetProject(ctx, "hooked")
	require.NoError(t, err)
	assert.Empty(t, got.InstallArgs)
	assert.Empty(t, got.RemoveArgs)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"install_args":[]`)
	assert.Contains(t, string(b), `"remove_args":[]`)

	require.NoError(t, d.SetProjectInstallArgs(ctx, p.ID, []string{"server", "shield", "--system"}))
	require.NoError(t, d.SetProjectRemoveArgs(ctx, p.ID, []string{"server", "shield", "--remove"}))
	got, err = d.GetProject(ctx, "hooked")
	require.NoError(t, err)
	assert.Equal(t, ArgList{"server", "shield", "--system"}, got.InstallArgs)
	assert.Equal(t, ArgList{"server", "shield", "--remove"}, got.RemoveArgs)
	assert.Empty(t, got.ServiceArgs, "the lists are separate columns")

	assert.Error(t, d.SetProjectInstallArgs(ctx, p.ID, []string{"a\tb"}))
	assert.Error(t, d.SetProjectRemoveArgs(ctx, p.ID, []string{""}))
	got, err = d.GetProject(ctx, "hooked")
	require.NoError(t, err)
	assert.Equal(t, ArgList{"server", "shield", "--system"}, got.InstallArgs, "a refused list stores nothing")
	assert.Equal(t, ArgList{"server", "shield", "--remove"}, got.RemoveArgs, "a refused list stores nothing")

	require.NoError(t, d.SetProjectInstallArgs(ctx, p.ID, nil))
	require.NoError(t, d.SetProjectRemoveArgs(ctx, p.ID, []string{}))
	got, err = d.GetProject(ctx, "hooked")
	require.NoError(t, err)
	assert.Empty(t, got.InstallArgs)
	assert.Empty(t, got.RemoveArgs)
}
