-- The deleted-branch pass reads the repository's branch list and keeps no state.
DROP TABLE IF EXISTS absent_refs;
DROP TABLE IF EXISTS known_refs;
