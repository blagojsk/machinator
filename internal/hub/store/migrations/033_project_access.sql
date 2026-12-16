-- 033_project_access.sql -- a grant of one role on one project to one member, a token restricted to one project, and a
-- task's last output kept on the task.
--
-- Every statement is guarded, so the file may run twice, and every schema change only adds: the previous release's
-- inserts name none of the new columns and keep working. The one data statement empties what it removes.

CREATE TABLE IF NOT EXISTS project_members (
    org_id     TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL,
    role       TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (project_id, user_id),
    FOREIGN KEY (org_id, user_id) REFERENCES memberships(org_id, user_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS project_members_org_user ON project_members(org_id, user_id);

ALTER TABLE project_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE project_members FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS project_members_org ON project_members;
CREATE POLICY project_members_org ON project_members
    USING (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on')
    WITH CHECK (org_id = current_setting('app.org_id', true) OR current_setting('app.across', true) = 'on');

ALTER TABLE tokens ADD COLUMN IF NOT EXISTS project_id TEXT REFERENCES projects(id) ON DELETE CASCADE;

ALTER TABLE application_tasks ADD COLUMN IF NOT EXISTS last_output TEXT NOT NULL DEFAULT '';

-- runbook_runs has forced row-level security and the runner sets no organization, so without this the statement below
-- matches no row as the role the hub runs as. The setting is local to this file's transaction.
SELECT set_config('app.across', 'on', true);

UPDATE runbook_runs SET results = (
        SELECT COALESCE(jsonb_agg(
            CASE WHEN r.item -> 'step' ->> 'kind' IN ('run_application_task', 'deploy_application', 'rollback_application')
                 THEN jsonb_set(r.item, '{output}', '""'::jsonb)
                 ELSE r.item END
            ORDER BY r.ord), '[]'::jsonb)
        FROM jsonb_array_elements(runbook_runs.results) WITH ORDINALITY AS r(item, ord)
    )
WHERE EXISTS (
    SELECT 1 FROM jsonb_array_elements(runbook_runs.results) AS e(item)
    WHERE e.item -> 'step' ->> 'kind' IN ('run_application_task', 'deploy_application', 'rollback_application')
      AND COALESCE(e.item ->> 'output', '') <> ''
);
