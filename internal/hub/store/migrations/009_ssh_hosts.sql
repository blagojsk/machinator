-- 009_ssh_hosts.sql -- SSH mode (FUTURE 1).
--
-- A second way to reach a host. Everything downstream of a report is
-- unchanged: an SSH host has the same samples, units, containers, processes,
-- listeners and events as an agent host, because the hub runs the same
-- collectors over the connection and hands the result to the same ingest.
-- Only how the machine is reached differs, and that is what these columns
-- hold.
--
-- The number is 009 even though 005, 007 and 010 are not on master: they are
-- in flight on other branches, and the runner applies whatever files exist,
-- in name order.

ALTER TABLE hosts ADD COLUMN mode TEXT NOT NULL DEFAULT 'agent' CHECK (mode IN ('agent', 'ssh'));

-- An SSH host has no token to present: the hub is the one that connects, and
-- it authenticates with a key, not with a secret the host holds. token_hash
-- therefore becomes nullable -- the UNIQUE index stays, and PostgreSQL
-- counts NULLs as distinct, so every SSH host can hold one.
ALTER TABLE hosts ALTER COLUMN token_hash DROP NOT NULL;

ALTER TABLE hosts ADD COLUMN ssh_address TEXT NOT NULL DEFAULT '';
ALTER TABLE hosts ADD COLUMN ssh_user TEXT NOT NULL DEFAULT '';
ALTER TABLE hosts ADD COLUMN ssh_port INTEGER NOT NULL DEFAULT 22;
-- Where the hub reads its private key from at connect time. The key itself
-- is never stored here or anywhere else in this database.
ALTER TABLE hosts ADD COLUMN ssh_key_path TEXT NOT NULL DEFAULT '';
-- The remote host's public key in authorized_keys line format, written on
-- first contact and verified on every connection after it. A public key is
-- not a secret; what it protects is the operator's certainty that the
-- machine answering today is the machine that answered yesterday. Empty
-- means nothing is pinned yet, which is what `host ssh-trust` restores.
ALTER TABLE hosts ADD COLUMN ssh_host_key TEXT NOT NULL DEFAULT '';

-- Which credential a host has is decided by its mode rather than remembered
-- at each call site: an agent host has a token and no address, an SSH host
-- an address and no token. HostByToken can therefore never resolve an SSH
-- host, and an agent host can never be picked up by the SSH poller, whatever
-- either query forgets to say.
ALTER TABLE hosts ADD CONSTRAINT hosts_mode_credential CHECK (
    (mode = 'agent' AND token_hash IS NOT NULL AND ssh_address = '')
    OR (mode = 'ssh' AND token_hash IS NULL AND ssh_address <> '')
);
