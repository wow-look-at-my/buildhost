package db

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateServiceArgs(t *testing.T) {
	t.Serial()
	for _, ok := range [][]string{nil, {}, {"serve"}, {"--config", "/a b"}, {`"q"`, "100%", "$X", "é"}} {
		assert.NoError(t, ValidateServiceArgs(ok), "%q", ok)
	}
	for _, bad := range [][]string{{""}, {"a\nb"}, {"a\rb"}, {"a\x00"}, {"\x7f"}, {"\u0085"}, {"\xff"}} {
		assert.Error(t, ValidateServiceArgs(bad), "%q", bad)
	}
	many := make([]string, MaxServiceArgs+1)
	for i := range many {
		many[i] = "x"
	}
	assert.Error(t, ValidateServiceArgs(many))
}

func TestServiceArgs_StoreAndJSON(t *testing.T) {
	t.Serial()
	d := openTestDB(t)
	ctx := context.Background()
	p := &Project{Name: "svc", Versioning: VersioningAuto}
	require.NoError(t, d.CreateProject(ctx, p))

	got, err := d.GetProject(ctx, "svc")
	require.NoError(t, err)
	assert.Empty(t, got.ServiceArgs, "a new project has no service args")
	b, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"service_args":[]`)

	require.NoError(t, d.SetProjectServiceArgs(ctx, p.ID, []string{"serve", "--config", "/a b"}))
	got, err = d.GetProject(ctx, "svc")
	require.NoError(t, err)
	assert.Equal(t, ServiceArgs{"serve", "--config", "/a b"}, got.ServiceArgs)

	assert.Error(t, d.SetProjectServiceArgs(ctx, p.ID, []string{"a\nb"}))
	got, err = d.GetProject(ctx, "svc")
	require.NoError(t, err)
	assert.Equal(t, ServiceArgs{"serve", "--config", "/a b"}, got.ServiceArgs, "a refused list stores nothing")

	require.NoError(t, d.SetProjectServiceArgs(ctx, p.ID, nil))
	got, err = d.GetProject(ctx, "svc")
	require.NoError(t, err)
	assert.Empty(t, got.ServiceArgs)
}
