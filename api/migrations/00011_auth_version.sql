-- +goose Up
ALTER TABLE app_users
    ADD COLUMN IF NOT EXISTS auth_version BIGINT NOT NULL DEFAULT 1;
