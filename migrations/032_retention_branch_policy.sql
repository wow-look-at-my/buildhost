-- The default branch and every other branch get separate retention rules.
-- branch_keep_n: published releases kept on each non-default branch, where
-- keep_n is the count for the project's default branch.
ALTER TABLE retention_settings ADD COLUMN branch_keep_n INTEGER NOT NULL DEFAULT 1;
