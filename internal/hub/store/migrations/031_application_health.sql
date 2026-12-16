-- 031_application_health.sql -- a container's own health, a finished container's exit code and restart policy, and
-- a check bound to the application it counts against.
--
-- Every statement is guarded, so the file may run twice, and every one only adds: the previous release's inserts
-- name neither column and keep working. The foreign key is composite so a check cannot name another organization's
-- application, and clears only application_id on delete: a plain SET NULL would null org_id, which is NOT NULL.

ALTER TABLE containers ADD COLUMN IF NOT EXISTS health TEXT NOT NULL DEFAULT '';
ALTER TABLE containers ADD COLUMN IF NOT EXISTS exit_code INTEGER;
ALTER TABLE containers ADD COLUMN IF NOT EXISTS restart_policy TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS applications_org_id_id ON applications (org_id, id);

ALTER TABLE checks ADD COLUMN IF NOT EXISTS application_id TEXT;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'checks_application_fk') THEN
        ALTER TABLE checks ADD CONSTRAINT checks_application_fk
            FOREIGN KEY (org_id, application_id) REFERENCES applications (org_id, id)
            ON DELETE SET NULL (application_id);
    END IF;
END
$$;
