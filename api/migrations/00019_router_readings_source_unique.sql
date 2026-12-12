-- +goose Up
-- Readings are unique per source and timestamp, not globally per timestamp (BUG-13).
-- With the old global key, a second source reading at the same instant was dropped while
-- its usage interval was still recorded. Idempotent: safe to replay on every migrate run.

ALTER TABLE router_readings DROP CONSTRAINT IF EXISTS router_readings_recorded_at_key;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'router_readings'::regclass
          AND conname = 'router_readings_source_recorded_at_key'
    ) THEN
        ALTER TABLE router_readings
            ADD CONSTRAINT router_readings_source_recorded_at_key UNIQUE (source, recorded_at);
    END IF;
END
$$;
-- +goose StatementEnd
