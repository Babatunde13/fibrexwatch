-- +goose Up
-- Allow at most one pending "collect now" request per source (BUG-10).
-- Idempotent: safe to replay on every migrate run.

-- Collapse duplicate pending requests, keeping the oldest one per source. Once no
-- duplicates remain this update matches nothing.
UPDATE collection_requests AS duplicate
SET completed_at = now(),
    error = 'superseded by an earlier pending request'
WHERE duplicate.completed_at IS NULL
  AND EXISTS (
      SELECT 1
      FROM collection_requests AS earlier
      WHERE earlier.source = duplicate.source
        AND earlier.completed_at IS NULL
        AND (earlier.requested_at, earlier.id) < (duplicate.requested_at, duplicate.id)
  );

CREATE UNIQUE INDEX IF NOT EXISTS collection_requests_pending_source_idx
    ON collection_requests (source)
    WHERE completed_at IS NULL;
