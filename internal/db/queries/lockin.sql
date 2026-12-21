-- name: GetPlatformLockIn :one
SELECT COUNT(*) FROM project_platform_lockin WHERE project_id = ?;

-- name: ApprovePlatformLockIn :exec
INSERT OR IGNORE INTO project_platform_lockin (project_id) VALUES (?);

-- name: RevokePlatformLockIn :exec
DELETE FROM project_platform_lockin WHERE project_id = ?;
