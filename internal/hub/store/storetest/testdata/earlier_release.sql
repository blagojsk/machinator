-- The rows an earlier release stored for two projects it deployed, as its own code wrote them. <org>, <host> and
-- <relay> stand for the ids a test gives, and <seal:x> for x sealed under the fixture's key. See earlier.go.

INSERT INTO git_sources (id, org_id, kind, name, config_ciphertext, public_key, created_at) VALUES
('3b6b2a55', '<org>', 'deploy_key', 'forge', '<seal:{"private_key":"example deploy key"}>', 'ssh-ed25519 example',
    '2026-01-01 08:00:02Z'),
('4d13281c', '<org>', 'github_app', 'github',
    '<seal:{"app_id":"1","installation_id":"2","app_private_key":"app key","webhook_secret":"hook key"}>',
    '', '2026-01-01 08:00:03Z');

INSERT INTO registries (id, org_id, name, server, username, secret_ciphertext, created_at) VALUES
('4bc9710a', '<org>', 'images', 'registry.example.test', 'ci', '<seal:example registry password>',
    '2026-01-01 08:00:04Z');

INSERT INTO projects (id, org_id, name, description, created_at) VALUES
('5c5dd082', '<org>', 'shop', 'deployed by an earlier release', '2026-01-01 08:01:05Z'),
('64553ebc', '<org>', 'ledger', 'deployed by an earlier release', '2026-01-01 08:02:08Z');

INSERT INTO environments (id, org_id, project_id, name, created_at) VALUES
('20d8433f', '<org>', '5c5dd082', 'production', '2026-01-01 08:01:05Z'),
('46975be2', '<org>', '5c5dd082', 'staging', '2026-01-01 08:01:05Z'),
('44dd2afe', '<org>', '64553ebc', 'production', '2026-01-01 08:02:08Z'),
('0b6933bb', '<org>', '64553ebc', 'staging', '2026-01-01 08:02:08Z'),
('aa11b3aa', '<org>', '5c5dd082', 'preview', '2026-01-01 08:03:13Z');

INSERT INTO applications (id, org_id, project_id, environment_id, name, kind, source, hosts, created_at, updated_at,
    hook_secret, source_id, base_dir, watch_paths, settings, registry_id, build_host_id) VALUES
('11d185e6', '<org>', '5c5dd082', '20d8433f', 'storefront', 'compose',
    '{"ref": "main", "url": "https://example.test/acme/shop.git"}', '{<host>}', '2026-01-01 08:01:06Z',
    '2026-01-01 08:02:11Z', '<seal:example hook secret>', '3b6b2a55', '', '{}',
    '{"services": {"web": {"cpus": 1, "memory": 268435456}}}', NULL, NULL),
('a9c7e808', '<org>', '64553ebc', '44dd2afe', 'api', 'dockerfile',
    '{"ref": "main", "url": "https://example.test/acme/ledger.git", "dockerfile": "Dockerfile"}', '{<host>}',
    '2026-01-01 08:02:09Z', '2026-01-01 08:02:09Z', NULL, '4d13281c', 'services/api', '{services/api}', '{}',
    '4bc9710a', '<relay>'),
('7cc323c8', '<org>', '5c5dd082', 'aa11b3aa', 'storefront-pr-7', 'compose',
    '{"ref": "feature-7", "url": "https://example.test/acme/shop.git"}', '{<relay>}', '2026-01-01 08:04:14Z',
    '2026-01-01 08:04:14Z', NULL, '3b6b2a55', '', '{}', '{}', NULL, NULL),
('91f862de', '<org>', '5c5dd082', 'aa11b3aa', 'storefront-next', 'compose',
    '{"ref": "next", "url": "https://example.test/acme/shop.git"}', '{<relay>}', '2026-01-01 08:05:16Z',
    '2026-01-01 08:05:16Z', NULL, '3b6b2a55', '', '{}', '{}', NULL, NULL);

INSERT INTO databases (id, org_id, project_id, environment_id, host_id, name, engine, version, credentials_ciphertext,
    public_port, status, created_at, stack_revision) VALUES
('036c9d55', '<org>', '5c5dd082', '20d8433f', '<host>', 'cache', 'postgresql', '18-alpine',
    '<seal:example shop database password>', '15432', 'running', '2026-01-01 08:01:07Z', '2'),
('9a847e98', '<org>', '64553ebc', '44dd2afe', '<host>', 'queue', 'redis', '7',
    '<seal:example ledger database password>', NULL, 'running', '2026-01-01 08:02:10Z', '2');

INSERT INTO preview_settings (org_id, application_id, enabled, host_id, max_count, max_age_days, cpus, memory,
    polled_at, poll_error, created_at, updated_at) VALUES
('<org>', '11d185e6', 'true', '<relay>', '3', '14', '1', '536870912', '2026-01-01 08:03:12Z', '',
    '2026-01-01 08:03:12Z', '2026-01-01 08:03:12Z');

INSERT INTO previews (org_id, id, base_application_id, application_id, kind, repository, number, label, ref,
    commit_sha, status, removal_reason, attempts, last_error, claimed_at, downed_at, deployed_at, created_at,
    updated_at) VALUES
('<org>', '5a7ce952', '11d185e6', '7cc323c8', 'pull_request', 'acme/shop', '7', '', 'feature-7',
    'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd', 'active', '', '0', '', '2026-01-01 08:04:15Z', NULL,
    '2026-01-01 08:46:41Z', '2026-01-01 08:04:15Z', '2026-01-01 08:46:41Z'),
('<org>', '5a52729d', '11d185e6', '91f862de', 'branch', '', '0', 'next', 'next',
    'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd', 'removing', 'dismissed', '0', 'the host is not reporting', NULL, NULL,
    NULL, '2026-01-01 08:05:17Z', '2026-01-01 08:06:22Z'),
('<org>', '711bd935', '11d185e6', NULL, 'pull_request', 'acme/shop', '5', '', 'feature-5',
    'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd', 'dismissed', 'dismissed', '0', '', NULL, NULL, NULL,
    '2026-01-01 08:06:19Z', '2026-01-01 08:06:23Z');

INSERT INTO deployments (id, org_id, application_id, host_id, number, kind, rollback_of, commit_sha, image_set, log,
    status, actor, created_at, started_at, finished_at, ref) VALUES
('bbc802d1', '<org>', '11d185e6', '<host>', '1', 'deploy', NULL, 'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd',
    '{"web": "sha256:abababababababababababababababababababababababababababababababab"}', E'the stack is up\n',
    'succeeded', 'operator', '2026-01-01 08:11:24Z', '2026-01-01 08:11:25Z', '2026-01-01 08:12:26Z', 'main'),
('c6ade6a2', '<org>', '11d185e6', '<host>', '2', 'deploy', NULL, 'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd',
    '{"web": "sha256:abababababababababababababababababababababababababababababababab"}', E'the stack is up\n',
    'failed', 'operator', '2026-01-01 08:17:27Z', '2026-01-01 08:17:28Z', '2026-01-01 08:18:29Z', 'main'),
('e8df8e6b', '<org>', '11d185e6', '<host>', '3', 'rollback', 'bbc802d1', 'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd',
    '{"web": "sha256:abababababababababababababababababababababababababababababababab"}', E'the stack is up\n',
    'succeeded', 'operator', '2026-01-01 08:23:30Z', '2026-01-01 08:23:31Z', '2026-01-01 08:24:32Z', 'main'),
('cd658e5d', '<org>', '11d185e6', '<host>', '4', 'deploy', NULL, '', '{}', '', 'running', 'operator',
    '2026-01-01 08:29:33Z', '2026-01-01 08:29:34Z', NULL, 'main'),
('ee37d298', '<org>', 'a9c7e808', '<host>', '1', 'deploy', NULL, 'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd',
    '{"web": "sha256:abababababababababababababababababababababababababababababababab"}', E'the stack is up\n',
    'succeeded', 'operator', '2026-01-01 08:34:35Z', '2026-01-01 08:34:36Z', '2026-01-01 08:35:37Z', 'main'),
('a259a5d3', '<org>', 'a9c7e808', '<host>', '2', 'deploy', NULL, '', '{}', '', 'queued', 'operator',
    '2026-01-01 08:40:38Z', NULL, NULL, 'main'),
('7f7887f7', '<org>', '7cc323c8', '<relay>', '1', 'deploy', NULL, 'c0ffeec0ffeec0ffeec0ffeec0ffeec0ffeeabcd',
    '{"web": "sha256:abababababababababababababababababababababababababababababababab"}', E'the stack is up\n',
    'succeeded', 'preview', '2026-01-01 08:45:39Z', '2026-01-01 08:45:40Z', '2026-01-01 08:46:41Z', 'main');

INSERT INTO domains (id, org_id, application_id, host_id, domain, service, port, is_primary, redirect_to, tls,
    created_at, instant) VALUES
('6a274114', '<org>', '11d185e6', '<host>', 'shop.example.test', 'web', '8080', 'true', NULL, 'true',
    '2026-01-01 08:47:42Z', 'false'),
('a5163d31', '<org>', '11d185e6', '<host>', 'www.shop.example.test', '', '0', 'false', '6a274114', 'true',
    '2026-01-01 08:47:43Z', 'false'),
('40ecec29', '<org>', 'a9c7e808', '<host>', 'api.apps.example.test', '', '8081', 'false', NULL, 'true',
    '2026-01-01 08:47:44Z', 'true'),
('b4717627', '<org>', '7cc323c8', '<relay>', 'pr-7.example.test', '', '8080', 'false', NULL, 'true',
    '2026-01-01 08:47:45Z', 'false');

INSERT INTO tunnel_credentials (id, org_id, provider, name, config_ciphertext, public_key, relay_host_id,
    created_at) VALUES
('c6eb52b1', '<org>', 'cloudflare', 'edge',
    '<seal:{"account_id":"acct","zone_id":"zone","api_token":"example tunnel token"}>', '', NULL,
    '2026-01-01 08:47:46Z'),
('3c7b4c3c', '<org>', 'relay', 'relay', '<seal:{"private_key":"example relay key"}>', 'ssh-ed25519 example',
    '<relay>', '2026-01-01 08:47:47Z');

INSERT INTO variables (id, org_id, scope, scope_id, name, value_ciphertext, secret, build_time, created_at,
    updated_at) VALUES
('5f372007', '<org>', 'organization', '', 'REGION', '<seal:eu>', 'false', 'false', '2026-01-01 08:47:49Z',
    '2026-01-01 08:47:49Z'),
('f622b8ff', '<org>', 'project', '5c5dd082', 'CURRENCY', '<seal:EUR>', 'false', 'false', '2026-01-01 08:47:51Z',
    '2026-01-01 08:47:51Z'),
('5d4f6a1a', '<org>', 'environment', '20d8433f', 'LOG_LEVEL', '<seal:info>', 'false', 'true', '2026-01-01 08:47:53Z',
    '2026-01-01 08:47:53Z'),
('b6994222', '<org>', 'application', '11d185e6', 'API_TOKEN', '<seal:example api token>', 'true', 'false',
    '2026-01-01 08:47:55Z', '2026-01-01 08:47:55Z'),
('1309020d', '<org>', 'environment', 'aa11b3aa', 'LOG_LEVEL', '<seal:debug>', 'false', 'false',
    '2026-01-01 08:47:57Z', '2026-01-01 08:47:57Z'),
('bce55e58', '<org>', 'application', '7cc323c8', 'API_TOKEN', '<seal:example preview token>', 'true', 'false',
    '2026-01-01 08:47:59Z', '2026-01-01 08:47:59Z'),
('6822044d', '<org>', 'application', 'a9c7e808', 'API_TOKEN', '<seal:example ledger token>', 'true', 'false',
    '2026-01-01 08:48:01Z', '2026-01-01 08:48:01Z');

INSERT INTO tags (org_id, kind, target_id, tag) VALUES
('<org>', 'application', '11d185e6', 'payments'),
('<org>', 'application', '7cc323c8', 'payments'),
('<org>', 'application', 'a9c7e808', 'payments'),
('<org>', 'environment', '20d8433f', 'payments'),
('<org>', 'environment', 'aa11b3aa', 'payments'),
('<org>', 'host', '<host>', 'payments'),
('<org>', 'project', '5c5dd082', 'payments');

INSERT INTO application_tasks (id, org_id, application_id, name, service, argv, schedule, enabled, last_run_at,
    last_status, created_at, last_output) VALUES
('3ab2864b', '<org>', '11d185e6', 'nightly', 'web', '{bin/report,--all}', 'every 1h', 'true', '2026-01-01 08:48:02Z',
    'succeeded', '2026-01-01 08:48:02Z', E'done\n');

INSERT INTO storage_targets (id, org_id, name, endpoint, region, bucket, access_key_id, secret_ciphertext, path_style,
    created_at) VALUES
('896b6b4e', '<org>', 'offsite', 'https://s3.example.test', 'eu', 'backups', 'example-access-key-id',
    '<seal:example storage secret>', 'true', '2026-01-01 08:48:03Z');

INSERT INTO backup_schedules (id, org_id, database_id, every_hours, at_minute, keep, target_id, last_run) VALUES
('53b7a460', '<org>', '036c9d55', '24', '30', '7', '896b6b4e', '2026-01-01 08:48:03Z');

INSERT INTO backups (id, org_id, database_id, target_id, key, size_bytes, status, log, started_at, finished_at,
    actor) VALUES
('a0768b58', '<org>', '036c9d55', '896b6b4e', 'dumps/0.gz', '4096', 'succeeded', E'dumped\n', '2026-01-01 08:49:04Z',
    '2026-01-01 08:49:05Z', 'schedule'),
('61f389e1', '<org>', '9a847e98', '896b6b4e', 'dumps/1.gz', '4096', 'succeeded', E'dumped\n', '2026-01-01 08:50:06Z',
    '2026-01-01 08:50:07Z', 'schedule'),
('a8a23e78', '<org>', '036c9d55', '896b6b4e', 'dumps/2.gz', '0', 'running', '', '2026-01-01 08:51:08Z', NULL,
    'schedule');

INSERT INTO cleanup_schedules (org_id, host_id, kinds, every_hours, when_disk_over, enabled, last_run) VALUES
('<org>', '<host>', '{images,volumes}', '24', NULL, 'true', NULL);

INSERT INTO cloud_credentials (id, org_id, provider, name, token_ciphertext, created_at) VALUES
('367b0e15', '<org>', 'hetzner', 'prod', '<seal:example cloud token>', '2026-01-01 08:52:09Z');

INSERT INTO cloud_servers (id, org_id, credential_id, provider, provider_id, name, region, size, image, ipv4, status,
    host_id, created_at, deleted_at, project_id, environment_id) VALUES
('87a4b00b', '<org>', '367b0e15', 'hetzner', 'srv-1', 'web-9', 'fsn1', 'cx22', 'ubuntu-24.04', '192.0.2.9', 'running',
    '<relay>', '2026-01-01 08:52:10Z', NULL, '5c5dd082', '20d8433f'),
('1269a09d', '<org>', '367b0e15', 'hetzner', '', 'web-10', 'fsn1', 'cx22', 'ubuntu-24.04', '', 'creating', NULL,
    '2026-01-01 08:52:11Z', NULL, '5c5dd082', '20d8433f'),
('dc800c10', '<org>', '367b0e15', 'hetzner', 'srv-3', 'web-11', 'fsn1', 'cx22', 'ubuntu-24.04', '192.0.2.9',
    'deleting', NULL, '2026-01-01 08:52:12Z', NULL, '5c5dd082', '20d8433f');

INSERT INTO runbooks (id, org_id, name, description, steps, created_by, created_at, updated_at) VALUES
('91a607c1', '<org>', 'release', 'deploy the shop',
    '[{"kind": "deploy_application", "application": "11d185e6", "needs_approval": false}]', 'operator',
    '2026-01-01 08:53:13Z', '2026-01-01 08:53:13Z');

INSERT INTO runbook_runs (id, org_id, runbook_id, status, requested_by, approved_by, current_step, results,
    created_at, started_at, finished_at) VALUES
('66ef419f', '<org>', '91a607c1', 'succeeded', 'operator', 'ops@example.test', '1',
    '[{"ok": true, "step": {"kind": "deploy_application", "application": "11d185e6", "needs_approval": false},'
    ' "output": "", "finished_at": "2026-01-01T08:54:15Z"}]',
    '2026-01-01 08:54:14Z', '2026-01-01 08:54:15Z', '2026-01-01 08:54:16Z'),
('9194f185', '<org>', '91a607c1', 'running', 'operator', 'ops@example.test', '0', '[]', '2026-01-01 08:55:17Z',
    '2026-01-01 08:55:18Z', NULL),
('ee02cbe0', '<org>', '91a607c1', 'pending_approval', 'operator', 'ops@example.test', '0', '[]',
    '2026-01-01 08:56:19Z', NULL, NULL),
('9dba5e9e', '<org>', '91a607c1', 'pending_approval', 'operator', '', '0', '[]', '2026-01-01 08:57:20Z', NULL, NULL);

INSERT INTO alerts (key, kind, host_id, subject, opened_at, resolved_at, last_notified, org_id, severity, message,
    held_by) VALUES
('runbook_pending||release', 'runbook_pending', NULL, 'release', '2026-01-01 08:57:20Z', NULL, '2026-01-01 08:57:20Z',
    '<org>', 'warning',
    'run 9dba5e9e of runbook release requested by operator needs approval: deploy_application 11d185e6', NULL);

INSERT INTO engine_targets (id, org_id, host_id, kind, name, database_id, url_ciphertext, created_at) VALUES
('b2efbbd9', '<org>', '<host>', 'postgresql', 'cache', '036c9d55', NULL, '2026-01-01 08:57:22Z'),
('f990958f', '<org>', '<host>', 'postgresql', 'outside', NULL, '<seal:postgres://monitor@127.0.0.1/app>',
    '2026-01-01 08:57:24Z'),
('a3ef152e', '<org>', '<host>', 'nginx', 'front', NULL, '<seal:http://127.0.0.1/nginx_status>',
    '2026-01-01 08:57:26Z');

INSERT INTO postgresql_samples (org_id, host_id, target_id, at, present, connections_used, connections_max,
    database_bytes, xact_commit, xact_rollback, cache_hit_ratio, is_replica, replication_lag_seconds,
    longest_query_seconds) VALUES
('<org>', '<host>', 'b2efbbd9', '2026-01-01 10:00:00Z', 'true', '90', '100', '1048576', '0', '0', '0.99', 'false',
    '0', '0'),
('<org>', '<host>', 'b2efbbd9', '2026-01-01 10:40:00Z', 'true', '91', '100', '1048576', '100', '0', '0.99', 'false',
    '0', '0'),
('<org>', '<host>', 'b2efbbd9', '2026-01-01 11:20:00Z', 'true', '92', '100', '1048576', '200', '0', '0.99', 'false',
    '0', '0');

INSERT INTO nginx_samples (org_id, host_id, target_id, at, present, active_connections, accepted, handled, requests,
    reading, writing, waiting) VALUES
('<org>', '<host>', 'a3ef152e', '2026-01-01 10:00:00Z', 'true', '4', '0', '0', '0', '0', '0', '3'),
('<org>', '<host>', 'a3ef152e', '2026-01-01 10:40:00Z', 'true', '5', '10', '10', '20', '0', '0', '3'),
('<org>', '<host>', 'a3ef152e', '2026-01-01 11:20:00Z', 'true', '6', '20', '20', '40', '0', '0', '3');

INSERT INTO postgresql_samples_5m (org_id, host_id, target_id, at, present, connections_used, connections_max,
    database_bytes, xact_commit, xact_rollback, cache_hit_ratio, is_replica, replication_lag_seconds,
    longest_query_seconds, min_connections_used, max_connections_used, min_cache_hit_ratio,
    max_cache_hit_ratio) VALUES
('<org>', '<host>', 'b2efbbd9', '2026-01-01 10:00:00Z', 'true', '90', '100', '1048576', '0', '0', '0.99', 'false',
    '0', '0', '90', '90', '0.99', '0.99'),
('<org>', '<host>', 'b2efbbd9', '2026-01-01 10:40:00Z', 'true', '91', '100', '1048576', '100', '0', '0.99', 'false',
    '0', '0', '91', '91', '0.99', '0.99'),
('<org>', '<host>', 'b2efbbd9', '2026-01-01 11:20:00Z', 'true', '92', '100', '1048576', '200', '0', '0.99', 'false',
    '0', '0', '92', '92', '0.99', '0.99');

INSERT INTO nginx_samples_5m (org_id, host_id, target_id, at, present, active_connections, accepted, handled,
    requests, reading, writing, waiting, min_active_connections, max_active_connections) VALUES
('<org>', '<host>', 'a3ef152e', '2026-01-01 10:00:00Z', 'true', '4', '0', '0', '0', '0', '0', '3', '4', '4'),
('<org>', '<host>', 'a3ef152e', '2026-01-01 10:40:00Z', 'true', '5', '10', '10', '20', '0', '0', '3', '5', '5'),
('<org>', '<host>', 'a3ef152e', '2026-01-01 11:20:00Z', 'true', '6', '20', '20', '40', '0', '0', '3', '6', '6');

INSERT INTO postgresql_samples_1h (org_id, host_id, target_id, at, present, connections_used, connections_max,
    database_bytes, xact_commit, xact_rollback, cache_hit_ratio, is_replica, replication_lag_seconds,
    longest_query_seconds, min_connections_used, max_connections_used, min_cache_hit_ratio,
    max_cache_hit_ratio) VALUES
('<org>', '<host>', 'b2efbbd9', '2026-01-01 10:00:00Z', 'true', '90.5', '100', '1048576', '50', '0', '0.99', 'false',
    '0', '0', '90', '91', '0.99', '0.99'),
('<org>', '<host>', 'b2efbbd9', '2026-01-01 11:00:00Z', 'true', '92', '100', '1048576', '200', '0', '0.99', 'false',
    '0', '0', '92', '92', '0.99', '0.99');

INSERT INTO nginx_samples_1h (org_id, host_id, target_id, at, present, active_connections, accepted, handled,
    requests, reading, writing, waiting, min_active_connections, max_active_connections) VALUES
('<org>', '<host>', 'a3ef152e', '2026-01-01 10:00:00Z', 'true', '4.5', '5', '5', '10', '0', '0', '3', '4', '5'),
('<org>', '<host>', 'a3ef152e', '2026-01-01 11:00:00Z', 'true', '6', '20', '20', '40', '0', '0', '3', '6', '6');

INSERT INTO alert_rules (id, org_id, name, host_id, metric, op, threshold, for_seconds, severity, enabled,
    created_at) VALUES
('e4fa92b7', '<org>', 'connections', '<host>', 'postgresql.connections_used_percent', 'gt', '80', '0', 'critical',
    'true', '2026-01-01 13:00:01Z');

INSERT INTO alert_rule_state (org_id, rule_id, host_id, breached_since, fired) VALUES
('<org>', 'e4fa92b7', '<host>', '2026-01-01 13:00:01Z', 'true');

UPDATE hosts SET proxy_enabled = 't', proxy_email = 'ops@example.test', wildcard_domain = 'apps.example.test',
    tunnel_id = 'c6eb52b1', tunnel_hostname = 'web-1.example.test', tunnel_provider_id = 'cf-1',
    tunnel_stack_revision = '1' WHERE id = '<host>';
