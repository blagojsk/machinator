-- 025_container_labels.sql -- container labels (FUTURE 11).
--
-- Docker's own labels travel with a container's snapshot so the hub can
-- group a container an existing deployment tool already manages into the
-- application it belongs to, from whatever labels that tool leaves behind,
-- without machinator naming that tool.
--
-- The number is 025 even though 012, 015, 018, 021, 022 and 024 are not on
-- master: they are in flight on other branches, and the runner applies
-- whatever files exist, in name order.

ALTER TABLE containers
    ADD COLUMN labels JSONB NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(labels) = 'object');
