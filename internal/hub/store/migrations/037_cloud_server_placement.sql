-- 037_cloud_server_placement.sql -- where a provisioned server was created for.
--
-- Both columns are nullable and each sets null when its project or environment is deleted. No check ties them: deleting
-- a project nulls the two through two referential actions in an order the database does not promise.

ALTER TABLE cloud_servers ADD COLUMN IF NOT EXISTS project_id TEXT REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE cloud_servers ADD COLUMN IF NOT EXISTS environment_id TEXT REFERENCES environments(id) ON DELETE SET NULL;
