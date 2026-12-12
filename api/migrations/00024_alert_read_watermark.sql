-- +goose Up
-- Per-user "read up to" watermark for alerts (BUG-24). "Mark all read" moves the watermark
-- instead of inserting one acknowledgement per alert; an alert counts as read when its time is
-- at or before the watermark. alert_acknowledgements keeps per-alert exceptions: is_read=true
-- marks one alert read, is_read=false keeps one alert unread even if the watermark covers it.
-- The worker prunes acknowledgements older than the raw retention window once their alert is gone.
-- Idempotent: safe to replay on every migrate run.

ALTER TABLE notification_preferences ADD COLUMN IF NOT EXISTS read_up_to timestamptz;

ALTER TABLE alert_acknowledgements
    ADD COLUMN IF NOT EXISTS is_read boolean NOT NULL DEFAULT true;

CREATE INDEX IF NOT EXISTS alert_acknowledgements_read_at_idx
    ON alert_acknowledgements (read_at);
