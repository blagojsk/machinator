-- 027_wildcard_domains.sql -- wildcard domains and instant addresses (FUTURE 38).
--
-- A host may carry a wildcard domain -- "apps.h1.example.com", say -- whose
-- DNS wildcard, "*.apps.h1.example.com", the operator has pointed at it.
-- NULL is a host with none, which is every host before this migration and
-- every host nobody has given one.
--
-- instant marks a domain the hub gave an application itself, at
-- "<application>-<environment>.<the host's wildcard domain>", rather than
-- one an operator chose. It changes nothing about how a row is routed --
-- HostRoutes reads it the same as any other -- only what a listing and the
-- dashboard say about where it came from.
ALTER TABLE hosts ADD COLUMN wildcard_domain TEXT;
ALTER TABLE domains ADD COLUMN instant BOOLEAN NOT NULL DEFAULT FALSE;
