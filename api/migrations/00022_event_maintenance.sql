-- +goose Up
-- Server-side maintenance suppression (BUG-22). Collector events record the maintenance
-- window that was active when they were written, so the API and alerting can treat them as
-- suppressed instead of critical. The active-window rule lives in SQL so the event inserts
-- and store.ActiveMaintenance share one definition. Idempotent: safe to replay.

ALTER TABLE collector_events
    ADD COLUMN IF NOT EXISTS maintenance_window_id BIGINT
        REFERENCES maintenance_windows (id) ON DELETE SET NULL;

-- Lookups only ever consider windows that have not been cancelled.
CREATE INDEX IF NOT EXISTS maintenance_windows_open_idx
    ON maintenance_windows (source, kind, ends_at)
    WHERE cancelled_at IS NULL;

-- maintenance_window_active is the only definition of "active". Weekly windows follow the wall
-- clock of the window's own time zone (also on DST change days) and may start on the previous
-- local day and run past midnight. An unknown time zone makes the window inactive rather than failing the
-- caller, because this runs inside every collector event insert.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION maintenance_window_active(w maintenance_windows, p_at timestamptz)
RETURNS boolean
LANGUAGE plpgsql
STABLE
AS $$
DECLARE
    local_at timestamp;
    day_offset integer;
    local_day date;
    window_start timestamp;
BEGIN
    IF w.cancelled_at IS NOT NULL THEN
        RETURN false;
    END IF;
    IF w.kind = 'one-off' THEN
        RETURN w.starts_at IS NOT NULL AND w.ends_at IS NOT NULL
            AND w.starts_at <= p_at AND p_at < w.ends_at;
    END IF;
    IF w.start_minute IS NULL OR w.duration_minutes IS NULL THEN
        RETURN false;
    END IF;
    BEGIN
        local_at := p_at AT TIME ZONE w.timezone;
    EXCEPTION WHEN invalid_parameter_value THEN
        RETURN false;
    END;
    FOREACH day_offset IN ARRAY ARRAY[0, 1] LOOP
        local_day := local_at::date - day_offset;
        IF extract(dow FROM local_day)::smallint = ANY (w.weekdays) THEN
            window_start := local_day + make_interval(mins => w.start_minute);
            IF local_at >= window_start
                AND local_at < window_start + make_interval(mins => w.duration_minutes) THEN
                RETURN true;
            END IF;
        END IF;
    END LOOP;
    RETURN false;
END;
$$;
-- +goose StatementEnd

-- active_maintenance_window_id returns the newest window active at p_at for p_source, or
-- NULL. A NULL p_source matches every source: most collector events carry no source.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION active_maintenance_window_id(p_source text, p_at timestamptz)
RETURNS bigint
LANGUAGE sql
STABLE
AS $$
    SELECT w.id
    FROM maintenance_windows w
    WHERE w.cancelled_at IS NULL
        AND (p_source IS NULL OR w.source = p_source)
        AND (w.kind = 'weekly' OR (w.starts_at <= p_at AND w.ends_at > p_at))
        AND maintenance_window_active(w, p_at)
    ORDER BY w.id DESC
    LIMIT 1
$$;
-- +goose StatementEnd
