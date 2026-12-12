-- +goose Up
-- Identity and capabilities reported by the router adapter, one row per source (BUG-20).
-- The worker writes this after it connects to the router, so the API can serve what the
-- adapter actually supports (including the worker's own ROUTER_WRITES_ENABLED setting)
-- instead of hard-coded values. Idempotent: safe to replay on every migrate run.

CREATE TABLE IF NOT EXISTS router_capabilities (
    source text PRIMARY KEY,
    manufacturer text NOT NULL DEFAULT '',
    model text NOT NULL DEFAULT '',
    firmware text NOT NULL DEFAULT '',
    connection_counters boolean NOT NULL DEFAULT false,
    connected_devices boolean NOT NULL DEFAULT false,
    device_counters boolean NOT NULL DEFAULT false,
    device_blocking boolean NOT NULL DEFAULT false,
    updated_at timestamptz NOT NULL DEFAULT now()
);
