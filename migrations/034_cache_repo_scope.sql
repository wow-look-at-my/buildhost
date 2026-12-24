-- Cache entries are shared across every branch and pull request of a
-- repository. ref records the ref that first saved the entry; it does not
-- scope a lookup. A key is written once per repository. When old rows held the
-- same key in more than one ref, the most recently used row stays.
CREATE TABLE cache_entries_new (
    repo_id     TEXT NOT NULL,
    ref         TEXT NOT NULL,
    key         TEXT NOT NULL,
    repo_path   TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    size        INTEGER NOT NULL,
    created_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    used_at     DATETIME NOT NULL DEFAULT (datetime('now')),
    reads       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (repo_id, key)
);

INSERT INTO cache_entries_new (repo_id, ref, key, repo_path, storage_key, size, created_at, used_at, reads)
SELECT e.repo_id, e.ref, e.key, e.repo_path, e.storage_key, e.size, e.created_at, e.used_at, e.reads
FROM cache_entries e
WHERE e.rowid = (
    SELECT x.rowid FROM cache_entries x
    WHERE x.repo_id = e.repo_id AND x.key = e.key
    ORDER BY x.used_at DESC, x.created_at DESC, x.ref DESC
    LIMIT 1
);

DROP TABLE cache_entries;
ALTER TABLE cache_entries_new RENAME TO cache_entries;
CREATE INDEX IF NOT EXISTS idx_cache_entries_storage_key ON cache_entries(storage_key);
CREATE INDEX IF NOT EXISTS idx_cache_entries_used_at ON cache_entries(used_at);
