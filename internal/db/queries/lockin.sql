-- name: GetPlatformLockIn :one
SELECT COUNT(*) FROM project_platform_lockin WHERE project_id = ?;

-- name: ApprovePlatformLockIn :exec
INSERT OR IGNORE INTO project_platform_lockin (project_id) VALUES (?);

-- name: RevokePlatformLockIn :exec
DELETE FROM project_platform_lockin WHERE project_id = ?;

-- name: CarryPlatformLockIn :exec
INSERT OR IGNORE INTO project_platform_lockin (project_id)
SELECT CAST(sqlc.arg(into_id) AS INTEGER) FROM project_platform_lockin AS src WHERE src.project_id = sqlc.arg(from_id);
