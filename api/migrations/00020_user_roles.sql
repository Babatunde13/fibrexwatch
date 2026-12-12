-- +goose Up
-- Authorization roles (BUG-16). New accounts default to the least-privileged role.
-- Accounts that already exist keep the full access they had before roles existed:
-- goose applies this migration once, so the backfill only touches pre-role accounts.

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'app_users'
          AND column_name = 'role'
    ) THEN
        ALTER TABLE app_users
            ADD COLUMN role TEXT NOT NULL DEFAULT 'viewer'
                CONSTRAINT app_users_role_check CHECK (role IN ('owner', 'admin', 'viewer'));
        UPDATE app_users SET role = 'owner';
    END IF;
END
$$;
-- +goose StatementEnd
