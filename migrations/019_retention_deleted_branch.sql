-- Deleted-branch window, in days. The dashboard's deleted-branch pass deletes a
-- branch's builds only after the branch stayed gone from the project's GitHub
-- repository for this long. 30 days by default; 0 turns the pass off and leaves
-- keep-N and the abandoned sweep untouched.
--
-- The window lives beside keep_n and recency_hours in the one policy row.
ALTER TABLE retention_settings ADD COLUMN deleted_branch_days INTEGER NOT NULL DEFAULT 30;
