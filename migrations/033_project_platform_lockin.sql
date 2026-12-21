-- A project in this table may publish Go binaries that go-toolchain did not
-- build. An admin adds the row on the dashboard. No row is the default: such
-- an upload is refused.
CREATE TABLE project_platform_lockin (
    project_id  INTEGER PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    approved_at DATETIME NOT NULL DEFAULT (datetime('now'))
);
