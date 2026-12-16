-- 035_stack_revision.sql -- which stacks were started with a secret on their command line.
--
-- Revision 1 is "started with the secret on the command line"; 2 is "started from the configuration file or the
-- env-file". A database this release creates is written with 2, a tunnel with what its agent reports. The
-- release before this one ignores both columns and a row it creates takes the default, 1, which is right.
--
-- Every statement is guarded, so the file may run twice, and every one only adds.

ALTER TABLE databases ADD COLUMN IF NOT EXISTS stack_revision INTEGER NOT NULL DEFAULT 1;
ALTER TABLE hosts ADD COLUMN IF NOT EXISTS tunnel_stack_revision INTEGER NOT NULL DEFAULT 1;
