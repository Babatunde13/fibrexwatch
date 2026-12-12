# FibreXWatch operations runbook

This runbook covers a first installation, normal operations, upgrades, backup and recovery, and common failures. The recommended deployment keeps FibreXWatch on the same network as the Huawei ONT because the worker must reach the router's private address.

## 1. Host requirements

- Docker Engine with Docker Compose v2.
- A Linux, macOS, or Windows host that can reach the router at `192.168.100.1`.
- Ports 5173, 5433, and 6379 available on loopback, or alternative values configured in `.env`.
- Enough persistent storage for the `fibrex_postgres` Docker volume.

Only the web port should be shared through ngrok or a reverse proxy. PostgreSQL and Redis are intentionally bound to `127.0.0.1`.

## 2. Configure the installation

Copy the environment template:

```sh
cp .env.example .env
```

At minimum, set a long random `POSTGRES_PASSWORD`, update the same password inside the native `DATABASE_URL`, and configure the router:

```env
POSTGRES_DB=fibrex
POSTGRES_USER=fibrex
POSTGRES_PASSWORD=a-long-random-password
DATABASE_URL=postgres://fibrex:a-long-random-password@localhost:5433/fibrex?sslmode=disable

ROUTER_ADDRESS=https://192.168.100.1:80
ROUTER_ADAPTER=huawei-web
ROUTER_USERNAME=your-router-user
ROUTER_PASSWORD=your-router-password
ROUTER_INSECURE_TLS=true
```

If the database password contains URI-reserved characters, percent-encode it in `DATABASE_URL`. Keep `.env` outside source control and restrict it with `chmod 600 .env` on Unix systems.

For a safe hardware-free check, use `ROUTER_ADAPTER=simulated` first.

## 3. Build and start everything

Build images, apply migrations, and start the services:

```sh
docker compose up -d --build
docker compose ps
```

The stack contains:

- `postgres`: persistent application data.
- `redis`: expiring sessions and login-attempt counters, kept across restarts in an append-only file.
- `migrate`: applies pending goose migrations, records them in `goose_db_version`, and exits successfully. A database created before goose is baselined on its first run (logged as `BASELINE`); see `api/cmd/migrate/README.md`.
- `api`: authenticated Go API available only inside the Compose network.
- `worker`: router ingestion process protected by a PostgreSQL singleton lock.
- `web`: compiled React application served by nginx, including the `/api` proxy.

Open `http://localhost:5173`. A login account must be created before the dashboard can be used.

## 4. Create the first account

```sh
docker compose run --rm --entrypoint /app/fibrex-users api create --role owner
```

The command prompts for the username and securely prompts twice for the password. The first account must be an `owner`; accounts created without `--role` are read-only viewers. Additional account operations are documented in `api/cmd/users/README.md`.

## 5. Verify collection

Follow the worker and API logs:

```sh
docker compose logs -f worker api
```

Check the externally reachable health endpoint through nginx:

```sh
curl -i http://localhost:5173/api/v1/health
```

The worker should log router discovery, authentication, and successful collection cycles. The first counter sample establishes a baseline; usage appears after a later sample produces a delta.

## 6. Share with ngrok

Keep the API behind the web container and tunnel only the frontend:

```env
ALLOWED_ORIGINS=http://localhost:5173,http://127.0.0.1:5173,https://your-domain.ngrok-free.app
AUTH_COOKIE_SECURE=true
```

Recreate the API after changing its environment and start the tunnel. When returning to plain local HTTP, set `AUTH_COOKIE_SECURE=false` again or the browser will correctly refuse to send the secure session cookie:

```sh
docker compose up -d --force-recreate api
ngrok http 5173
```

Do not tunnel ports 5433 or 6379, the router interface, or a separately published API port.

Through this tunnel, nginx sees the Docker gateway address for every visitor, so all visitors share the login limits: five failed logins by anyone block that username for everyone for up to 15 minutes. To count visitors separately, uncomment the `set_real_ip_from`, `real_ip_header`, and `real_ip_recursive` lines in `web/nginx.conf`, then run `docker compose up -d --build web`. Use the gateway address from `docker compose logs web` (the first field of each request) if it is not `172.31.255.1`. Do this only while the web port stays bound to `127.0.0.1`.

## 7. Routine operations

Inspect service state and recent logs:

```sh
docker compose ps
docker compose logs --tail=200 api worker web
```

Restart one component:

```sh
docker compose restart worker
```

Stop the stack without deleting stored data:

```sh
docker compose down
```

PostgreSQL data and Redis sessions remain in named volumes. Do not add `--volumes` unless permanent deletion is intended.

Restarting or recreating Redis does not sign anyone out or reset the login limits. Sessions still expire `AUTH_SESSION_TTL` after login, including while Redis is stopped. To sign everyone out on purpose, delete the sessions:

```sh
docker compose exec redis sh -c "redis-cli --scan --pattern 'fibrexwatch:session:*' | xargs -r redis-cli del"
```

This leaves the login limits in place. To sign out one account, reset its password or disable it.

## 8. Upgrade

Back up PostgreSQL first, update the source, then rebuild:

```sh
make backup
git pull
docker compose up -d --build
docker compose ps
```

The migration container runs before the API and worker start and applies only migrations that are not yet recorded in `goose_db_version`. Review `docker compose logs migrate` if it exits unsuccessfully.

An upgrade from a version without the `fibrex_redis` volume signs everyone out once.

If startup fails with `networks have overlapping IPv4` or `Pool overlaps`, another Docker network uses `172.31.255.0/28`. The containers that were already running are left alone. Set `PROXY_SUBNET_PREFIX` in `.env` to three free octets, for example `172.30.255`, and run `docker compose up -d` again.

## 9. Backup and restore

Create a timestamped SQL backup:

```sh
make backup
```

Protect backup files because they contain password hashes and network metadata:

```sh
chmod 600 backups/*.sql
```

To restore, stop writers, start PostgreSQL, and load the selected backup:

```sh
docker compose stop api worker
docker compose up -d postgres
make restore BACKUP=backups/fibrex-YYYYMMDD-HHMMSS.sql
docker compose up -d
```

`make restore` loads the dump in one transaction, then runs `migrate` to apply newer migrations.
A dump taken before goose (no `goose_db_version` in the file) also gets `00001`–`00017` replayed
first; see `api/cmd/migrate/README.md`. A dump from an older schema cannot be loaded over a newer
database (newer tables reference the dumped ones), so the restore rolls back; restore it into an
empty database instead: `docker compose down -v` (deletes the PostgreSQL and Redis volumes, so it also signs everyone out), then
`docker compose up -d postgres` alone, not `make db-up`, which would migrate it first.

Redis is not part of the backup. Its `fibrex_redis` volume holds live session data (usernames and hashes of session tokens), so do not share, copy or commit it. Losing it only signs everyone out and clears the login limits. After restoring an older PostgreSQL backup, sign everyone out (section 7): the restore also brings back older account versions, which could make a revoked session valid again until it expires.

## 10. Troubleshooting

### API repeatedly restarts

Check `docker compose logs api`. The API fails closed when PostgreSQL or Redis is unavailable. Confirm both health checks pass and that the migration service exited with status zero.

### Login always fails

If the message is "invalid username or password", run the user list command and create or reset an account if needed.

If the message is "too many login attempts" (HTTP 429), one of three limits was reached. Each counts failed logins in a 15-minute window that starts with the first failure, and the `Retry-After` response header gives the remaining seconds:

- 5 for one username from one client address.
- 30 from one client address across all usernames.
- 100 for one username across all addresses. Reaching this one suggests guessing from many addresses; check the web access log.

An IPv6 client is counted by its /64 network. Resetting the password does not clear the counters. To clear all of them without signing anyone out:

```sh
docker compose exec redis sh -c "redis-cli --scan --pattern 'fibrexwatch:login:*' | xargs -r redis-cli del"
```

If one person's mistakes block other people, the API cannot tell clients apart. See the ngrok note in section 6, and for a native API behind your own proxy set `TRUSTED_PROXIES`.

If the message is "authentication service unavailable" (HTTP 503), Redis is unreachable or refusing writes, for example because the Docker disk is full. Logins are refused until it recovers. Check `docker compose logs redis`.

### Worker cannot reach the router

Confirm the Docker host itself can open `ROUTER_ADDRESS`, verify credentials by logging into the router, and read `docs/HUAWEI.md`. Docker Desktop and VPN/firewall rules can prevent containers from reaching private LAN addresses even when the host can.

### Worker says another instance is running

Use `docker compose ps` and stop any native worker. The PostgreSQL advisory lock intentionally permits only one active ingestion process.

### Dashboard loads but API requests fail

Check nginx and API logs, verify the API health check, and ensure the browser origin exactly matches `ALLOWED_ORIGINS`. With HTTPS, `AUTH_COOKIE_SECURE` must be `true`; with plain localhost HTTP, it must be `false`.
