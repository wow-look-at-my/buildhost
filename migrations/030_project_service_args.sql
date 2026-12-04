-- The arguments the create_service unit and the brew service block pass to
-- the project's binary, as a JSON array of strings. The empty array runs the
-- binary with no arguments.
ALTER TABLE projects ADD COLUMN service_args TEXT NOT NULL DEFAULT '[]';
