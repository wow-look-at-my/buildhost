-- The arguments the generated deb's postinst (install_args) and prerm
-- (remove_args) run the project's binary with, as root, each a JSON array of
-- strings. The empty array runs nothing.
ALTER TABLE projects ADD COLUMN install_args TEXT NOT NULL DEFAULT '[]';
ALTER TABLE projects ADD COLUMN remove_args TEXT NOT NULL DEFAULT '[]';
