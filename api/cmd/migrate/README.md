# Migration command

`migrate` applies the SQL migrations in `api/migrations/` to `DATABASE_URL` using
[goose](https://github.com/pressly/goose). The migrations are embedded in the binary. Applied
versions are recorded in the `goose_db_version` table, so each migration runs exactly once.

## Usage

Docker Compose runs it automatically: the `migrate` service starts after PostgreSQL is healthy and
must exit successfully before the API and worker start.

```sh
docker compose up -d --build     # migrate runs as part of the stack
docker compose logs migrate      # see what was applied
make db-up                       # PostgreSQL, Redis and migrate only
```

Natively, against the `DATABASE_URL` in `.env`:

```sh
make migrate
```

Re-running is a no-op when nothing is pending.

## Adding a migration

Create the next numbered file, for example `api/migrations/00020_short_name.sql`, starting with:

```sql
-- +goose Up
CREATE TABLE ...;
```

Wrap any statement that contains semicolons inside its body (`DO $$ ... $$`, functions, triggers)
in `-- +goose StatementBegin` / `-- +goose StatementEnd`. Each file runs in one transaction. Never
edit a migration that another installation may already have applied. Down migrations are not used.

## Databases created before goose

Until goose was adopted, Compose replayed every SQL file with `psql` on each start and recorded
nothing. Those databases contain migrations `00001`–`00017` but have no `goose_db_version` table.
Replaying them is unsafe (`00002` rewrites data), so `migrate` baselines them first:

| `goose_db_version` exists | `router_readings` exists | `notification_preferences` exists | Action |
| --- | --- | --- | --- |
| yes | any | any | Normal goose `up`. |
| no | no | any | Fresh database: goose runs every migration. |
| no | yes | yes | Baseline: record versions 1–17 as applied **without running them**, then run 18 onwards. |
| no | yes | no | Refuse with an error: the pre-goose schema is incomplete. |

The baseline is logged as a `BASELINE` warning. It runs in one transaction under an advisory lock,
so an interrupted run leaves no version table and the next run decides again. The baseline version
(17) is fixed and must never change.

If the command refuses a partial pre-goose schema, apply the remaining pre-goose files
(`00001`–`00017`) with `psql -v ON_ERROR_STOP=1 -f <file>` in order, then run `migrate` again.

### Restoring an old backup

`pg_dump` backups taken after this change include `goose_db_version`, so `make restore` keeps the
schema and the version history consistent; it runs `migrate` afterwards to apply anything newer.

A backup taken **before** goose was adopted has no `goose_db_version`, and `pg_dump --clean`
leaves the current one in place even though the restored tables are older (possibly older than
`00017`). For such a file `make restore` replays `00001`–`00017` with psql, as the old compose
service did, drops `goose_db_version`, and runs `migrate`, which baselines at `00017` and applies
the newer migrations.

## Tests

```sh
cd api && go test ./cmd/migrate
```

The baseline decision is unit-tested. The full flow (fresh database, pre-goose database, re-run)
runs only when `MIGRATE_TEST_ADMIN_URL` points to a role that may create databases; the tests create
and drop their own `fibrex_goose_test` database and never touch application data:

```sh
MIGRATE_TEST_ADMIN_URL='postgres://<user>:<password>@localhost:5433/postgres?sslmode=disable' \
  go test ./cmd/migrate
```
