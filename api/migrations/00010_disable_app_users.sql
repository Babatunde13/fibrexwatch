-- +goose Up
ALTER TABLE app_users
    ADD COLUMN IF NOT EXISTS disabled_at TIMESTAMPTZ;
