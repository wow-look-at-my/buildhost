package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tempStoreMemory is the value of PRAGMA temp_store that keeps a sort off the disk.
const tempStoreMemory = 2

// A read that sorts must not need the temporary directory: the dashboard is what an operator opens when a disk is full.
func TestEveryConnectionSortsInMemory(t *testing.T) {
	t.Serial()
	d := openTestDB(t)

	for name, pool := range map[string]*sql.DB{"writer": d.DB, "reader": d.readDB} {
		var mode int
		require.NoError(t, pool.QueryRowContext(context.Background(), "PRAGMA temp_store").Scan(&mode), name)
		assert.Equal(t, tempStoreMemory, mode, name)
	}
}
