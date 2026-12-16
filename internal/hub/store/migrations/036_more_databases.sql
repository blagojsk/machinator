-- 036_more_databases.sql -- the databases table accepts the engine mariadb.
--
-- It replaces the engine check 021 wrote inline, under the name PostgreSQL gave it. Dropping and adding the same
-- constraint leaves one check on the column whenever the file runs, so it may run twice. The release before this one
-- writes only the three engines it knew, all of which the new check accepts.

ALTER TABLE databases DROP CONSTRAINT IF EXISTS databases_engine_check;
ALTER TABLE databases ADD CONSTRAINT databases_engine_check
    CHECK (engine IN ('postgresql', 'mysql', 'mariadb', 'redis'));
