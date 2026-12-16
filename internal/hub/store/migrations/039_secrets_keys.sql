-- 039_secrets_keys.sql -- the hub's data keys and recovery key, each wrapped under the key the operator places.
--
-- A hub with no row here is in direct mode and behaves as the release before this one did. Nothing is rewritten and
-- no column is added to an existing table. Every statement is guarded, so the file may run twice.

CREATE TABLE IF NOT EXISTS secrets_keys (
    purpose       TEXT NOT NULL CHECK (purpose IN ('data', 'recovery')),
    generation    INTEGER NOT NULL CHECK (generation >= 1),
    state         TEXT NOT NULL CHECK (state IN ('active', 'previous', 'retired')),
    wrapped       BYTEA,
    created_at    TIMESTAMPTZ NOT NULL,
    resealed_at   TIMESTAMPTZ,
    retired_at    TIMESTAMPTZ,
    started_by    TEXT CHECK (started_by IN ('schedule', 'cli')),
    recorded_at   TIMESTAMPTZ,
    last_error    TEXT,
    last_error_at TIMESTAMPTZ,
    PRIMARY KEY (purpose, generation),
    CHECK ((state = 'retired') = (wrapped IS NULL))
);

CREATE UNIQUE INDEX IF NOT EXISTS secrets_keys_one_active ON secrets_keys (purpose) WHERE state = 'active';
CREATE UNIQUE INDEX IF NOT EXISTS secrets_keys_one_previous ON secrets_keys (purpose) WHERE state = 'previous';
