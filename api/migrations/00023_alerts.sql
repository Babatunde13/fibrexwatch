-- +goose Up
-- Server-side alerts evaluated by the worker's alert engine (BUG-23). An alert is open while
-- resolved_at is null; at most one open alert exists per dedupe_key, so re-evaluating a rule
-- refreshes the open alert instead of creating a duplicate. Alerts opened during a maintenance
-- window are kept (suppressed) but never delivered. Idempotent: safe to replay.

CREATE TABLE IF NOT EXISTS alerts (
    id BIGSERIAL PRIMARY KEY,
    source TEXT NOT NULL,
    kind TEXT NOT NULL,
    severity TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    title TEXT NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    dedupe_key TEXT NOT NULL CHECK (length(dedupe_key) BETWEEN 1 AND 200),
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at TIMESTAMPTZ,
    maintenance_window_id BIGINT REFERENCES maintenance_windows (id) ON DELETE SET NULL,
    suppressed BOOLEAN NOT NULL DEFAULT FALSE,
    data JSONB NOT NULL DEFAULT '{}'::jsonb
);

CREATE UNIQUE INDEX IF NOT EXISTS alerts_open_dedupe_idx
    ON alerts (dedupe_key) WHERE resolved_at IS NULL;

-- Used to check whether a device or event already raised an alert, resolved or not.
CREATE INDEX IF NOT EXISTS alerts_dedupe_key_idx ON alerts (dedupe_key);

CREATE INDEX IF NOT EXISTS alerts_source_id_idx ON alerts (source, id DESC);

-- When the engine first ran for a source. Devices first seen, and events recorded, before this
-- instant are the baseline and never raise an alert, so upgrading does not alert on every
-- device that is already known.
CREATE TABLE IF NOT EXISTS alert_engine_state (
    source TEXT PRIMARY KEY,
    baseline_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
