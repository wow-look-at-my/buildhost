-- absent_refs holds the time the deleted-branch pass first got a 404 from GitHub
-- for a branch of a project. The pass deletes a branch's builds only after the
-- branch stays absent for the whole deleted-branch window, so one 404 deletes
-- nothing. A pass that finds the branch again removes the row.
CREATE TABLE absent_refs (
    project_id      INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    git_branch      TEXT NOT NULL,
    first_absent_at DATETIME NOT NULL,
    PRIMARY KEY (project_id, git_branch)
);

-- retired_versions holds the version of each published release that retention
-- deleted. A version is never given to a second release: a download URL of the
-- first one is served as immutable, so a cache can still hold its bytes.
CREATE TABLE retired_versions (
    project_id  INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    version     TEXT NOT NULL,
    version_num INTEGER NOT NULL,
    retired_at  DATETIME NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (project_id, version)
);
