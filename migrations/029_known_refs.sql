-- known_refs holds each branch, tag or pull request ref that buildhost has proof
-- existed in the project's GitHub repository. The proof is a publish whose OIDC
-- token names that ref, or a deleted-branch pass that found the ref on GitHub.
--
-- A release's git_branch is a free label. A publisher can record a fork's
-- branch, a channel name or a commit there, and GitHub answers 404 for each.
-- The deleted-branch pass therefore deletes only for a ref in this table.
CREATE TABLE known_refs (
    project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    git_branch TEXT NOT NULL,
    known_at   DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, git_branch)
);
