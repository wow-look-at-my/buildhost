// Cache entries are shared across every branch of a repository.

package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CacheMatch is the entry a restore found. Ref is the ref that first saved it.
type CacheMatch struct {
	Ref        string
	Key        string
	StorageKey string
	Size       int64
}

// FindCache answers the entry a restore reads: the exact key, then each
// restore key as a prefix, newest first. Entries belong to the repository,
// not to a branch.
func (d *DB) FindCache(ctx context.Context, repoID, key string, restoreKeys []string) (CacheMatch, bool, error) {
	row, err := d.rq.GetCacheEntry(ctx, GetCacheEntryParams{RepoID: repoID, Key: key})
	if err == nil {
		return CacheMatch{Ref: row.Ref, Key: row.Key, StorageKey: row.StorageKey, Size: row.Size}, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CacheMatch{}, false, fmt.Errorf("get cache entry: %w", err)
	}
	for _, prefix := range restoreKeys {
		row, err := d.rq.FindCacheEntryByPrefix(ctx, FindCacheEntryByPrefixParams{RepoID: repoID, Prefix: prefix})
		if err == nil {
			return CacheMatch{Ref: row.Ref, Key: row.Key, StorageKey: row.StorageKey, Size: row.Size}, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return CacheMatch{}, false, fmt.Errorf("find cache entry: %w", err)
		}
	}
	return CacheMatch{}, false, nil
}

// GetCache returns the entry the repository holds under key.
func (d *DB) GetCache(ctx context.Context, repoID, key string) (CacheMatch, bool, error) {
	row, err := d.rq.GetCacheEntry(ctx, GetCacheEntryParams{RepoID: repoID, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return CacheMatch{}, false, nil
	}
	if err != nil {
		return CacheMatch{}, false, fmt.Errorf("get cache entry: %w", err)
	}
	return CacheMatch{Ref: row.Ref, Key: row.Key, StorageKey: row.StorageKey, Size: row.Size}, true, nil
}

// PutCache records blob under key for the repository. ref is the ref that
// saved it. A key is written once, so it reports false and changes nothing
// when the repository already holds the key.
func (d *DB) PutCache(ctx context.Context, repoID, ref, key, repoPath string, blob RunBlob) (bool, error) {
	n, err := d.q.InsertCacheEntry(ctx, InsertCacheEntryParams{
		RepoID: repoID, Ref: ref, Key: key, RepoPath: repoPath, StorageKey: blob.StorageKey, Size: blob.Size,
	})
	if err != nil {
		return false, fmt.Errorf("put cache entry: %w", err)
	}
	return n == 1, nil
}

// MarkCacheRead counts one restore of the entry and moves its last use to now.
func (d *DB) MarkCacheRead(ctx context.Context, repoID, key string) error {
	if err := d.q.MarkCacheEntryRead(ctx, MarkCacheEntryReadParams{RepoID: repoID, Key: key}); err != nil {
		return fmt.Errorf("mark cache entry read: %w", err)
	}
	return nil
}

// ListCacheEntries returns every entry, least recently used first.
func (d *DB) ListCacheEntries(ctx context.Context) ([]CacheEntry, error) {
	rows, err := d.q.ListCacheEntries(ctx)
	if err != nil {
		return nil, fmt.Errorf("list cache entries: %w", err)
	}
	return rows, nil
}

// DeleteCache forgets the entry. The caller deletes its blob once nothing else
// references it.
func (d *DB) DeleteCache(ctx context.Context, repoID, key string) error {
	if err := d.q.DeleteCacheEntry(ctx, DeleteCacheEntryParams{RepoID: repoID, Key: key}); err != nil {
		return fmt.Errorf("delete cache entry: %w", err)
	}
	return nil
}
