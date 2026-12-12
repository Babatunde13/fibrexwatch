# FibreXWatch

A localhost-first MTN FibreX data-usage and home-network monitor built with Go, PostgreSQL, and React.

FibreXWatch is open-source software available under the [MIT License](LICENSE). Contributions are welcome; read [CONTRIBUTING.md](CONTRIBUTING.md) before getting started.

The application runs a standalone ingestion worker, a read-only API, PostgreSQL, and a React dashboard. The Huawei worker records WAN usage and connected-device snapshots from the local ONT.

See [the operations runbook](docs/RUNBOOK.md) for complete setup and maintenance, and [the Huawei integration guide](docs/HUAWEI.md) for router setup, capabilities, and troubleshooting.

## Requirements

- Go 1.26.12+
- Node.js 22+
- Docker with Compose

## Start locally

For the complete Docker deployment, copy and edit the environment file, then start the entire stack:

```sh
cp .env.example .env
docker compose up -d --build
docker compose run --rm --entrypoint /app/fibrex-users api create --role owner
```

Open `http://localhost:5173`. PostgreSQL, Redis, migrations, the API, the ingestion worker, and the production web frontend are all managed by Compose. See the [runbook](docs/RUNBOOK.md) before configuring router credentials or exposing the application.

For native application development with only PostgreSQL and Redis in Docker:

```sh
cp .env.example .env
make db-up
cd web && npm install && cd ..
make create-user ROLE=owner
```

Start each application process in its own terminal:

```sh
make worker
make api
make web
```

Open `http://localhost:5173`. The native API health endpoint is `http://localhost:8081/api/v1/health`.

Each Go command has its own reference:

- [API server](api/cmd/server/README.md)
- [Ingestion worker](api/cmd/worker/README.md)
- [User administration](api/cmd/users/README.md)
- [Database migrations](api/cmd/migrate/README.md)

## Database migrations

Schema changes live in `api/migrations/` as numbered goose SQL files. The Compose `migrate` service applies pending migrations on every `docker compose up` (and `make db-up`) and records them in the `goose_db_version` table, so each file runs once. Run `make migrate` to apply them natively against `DATABASE_URL`. Databases created before goose was adopted are baselined automatically on the first run; see the [migration command reference](api/cmd/migrate/README.md).

## Notifications

The worker evaluates alerts every minute and stores them in PostgreSQL, so they are recorded while no dashboard is open and every browser sees the same list. Rules cover collection failures and gaps, data-plan thresholds and projections, network quality, new devices, router counter resets, and finished reports. Devices that were already known when alerting first ran do not raise an alert.

Set `ALERT_WEBHOOK_URL` to receive a JSON `POST` when an alert opens (`alert.opened`) or its condition clears (`alert.resolved`). A failed delivery is retried once and then logged; a retry after a timeout can arrive twice, so use `alert.id` with `event` to drop duplicates. The payload is the stored alert, including its message, which can contain a device name (or its MAC address when it has none) and a router error, so point the URL only at a service you trust with that. Alerts raised during a maintenance window are stored but not delivered, unless the condition is still present when the window ends. The worker cannot report its own absence: if it stops, the gap is reported when it resumes.

Browser notifications are optional, follow each user's delivery preferences, and work only while the dashboard is open. They require a secure context: HTTPS or localhost. Email, SMS, and mobile push are not supported.

## Usage analytics

The dashboard provides hourly heatmaps, peak-period and previous-period comparisons, router-wide usage exports, and per-device online-duration history. The Huawei HG8145X7-10 firmware exposes device presence and connection details but not cumulative per-device byte counters, so FibreXWatch does not estimate or rank device data usage.

## Login and ngrok sharing

Create one or more dashboard accounts before exposing FibreXWatch. Passwords are entered in a hidden terminal prompt, hashed with bcrypt, and stored in PostgreSQL:

```sh
make create-user ROLE=owner
make create-user USERNAME=friend
make list-users
```

New accounts get the read-only `viewer` role unless `ROLE` is given, so create the first account as `owner`. Roles are `owner`, `admin` and `viewer`; change one with `make set-role USERNAME=friend ROLE=admin`. See [User administration](api/cmd/users/README.md#roles) for what each role may do.

Reset a password interactively with `make reset-password`. You can also skip its username prompt with `make reset-password USERNAME=friend`. Disable an account with `make disable-user USERNAME=friend`. Password entry is always hidden. API startup never creates or changes accounts. The API always requires an account, so create the first one before signing in. Resetting a password or disabling an account immediately invalidates its existing sessions.

For ngrok, use one tunnel to the Vite server. Vite proxies `/api` to the Go API, keeping login cookies on one origin:

```env
VITE_API_URL=
VITE_API_PROXY_TARGET=http://localhost:8081
VITE_ALLOWED_HOSTS=.ngrok-free.app,localhost
ALLOWED_ORIGINS=https://your-domain.ngrok-free.app
AUTH_COOKIE_SECURE=true
```

Then run `make api`, `make web`, and `ngrok http 5173`. The API uses Redis-backed sessions, an HttpOnly session cookie, CSRF protection, and login throttling. `make db-up` starts both PostgreSQL and Redis on loopback-only ports. Sessions and login limits survive a Redis restart; see the [runbook](docs/RUNBOOK.md#7-routine-operations) to sign everyone out on purpose. Never expose PostgreSQL, Redis, the worker, or the router admin interface through ngrok.

### Login limits and reverse proxies

In each 15-minute window the API allows 5 failed logins per username and client address, 30 per client address across all usernames, and 100 per username across all addresses. The last limit is high so that one other client cannot lock a user out. An IPv6 client is counted by its /64 network.

Client addresses come from `X-Forwarded-For` only when the request arrives from loopback or from a proxy in `TRUSTED_PROXIES` (comma-separated IPs or CIDRs; invalid values stop startup). Compose sets this itself to the fixed address of the web container on a small dedicated network. If `172.31.255.0/28` is already in use on the host, change `PROXY_SUBNET_PREFIX`.

Clients can be told apart only if their addresses reach nginx. With Docker Desktop, or when a tunnel such as ngrok on the host forwards to the Compose web port, nginx sees the Docker gateway address for everyone. All clients then share the limits, and 5 bad attempts from one of them block that username for all of them. The native setup above (ngrok to Vite to the API) does not have this limit. If a reverse proxy that you run is in front of the web container, see the note in [web/nginx.conf](web/nginx.conf).

Both Go commands load the root `.env`. The worker is the only process that connects to and authenticates with the router; the API only reads PostgreSQL.

To exercise the complete collection and aggregation pipeline before a hardware adapter is configured, run the worker with the local simulator:

```sh
ROUTER_ADAPTER=simulated COLLECTION_INTERVAL=5s make worker
```

After two readings, the dashboard displays simulated daily and monthly usage. The simulator does not invent connected devices, so device counts remain zero until a router adapter supplies a client list.

## Huawei MTN ONT discovery

For the complete setup and troubleshooting reference, see [Huawei ONT integration](docs/HUAWEI.md).

The detected device is a Huawei HG8145X7-10 with an MTN-customized web interface at `https://192.168.100.1:80`. The self-signed local certificate requires `ROUTER_INSECURE_TLS=true` for discovery.

```sh
ROUTER_ADDRESS=https://192.168.100.1:80 \
ROUTER_ADAPTER=huawei-web \
ROUTER_INSECURE_TLS=true \
make worker
```

This starts read-only authenticated collection from the confirmed Huawei statistics interface.

Add credentials only to the gitignored root `.env` file:

```env
ROUTER_USERNAME=your_router_username
ROUTER_PASSWORD=your_router_password
```

The worker loads `.env` from the repository root when started with `make worker`. Huawei authentication is limited to one attempt per worker process to avoid triggering the router's failed-login lockout. Passwords are never returned by the API or written to logs.

## Verify

```sh
make test
make build
```

`make test` runs the Go tests, the frontend lint and the frontend tests (Vitest). To run only the frontend tests, use `cd web && npm test`, or `npm run test:watch` while editing.

## Backup and move to a new server

Create a complete timestamped PostgreSQL backup:

```sh
make backup
```

Copy the resulting file from `backups/` to the new server, start its database, and restore it before starting the worker:

```sh
make db-up
make restore BACKUP=backups/fibrex-YYYYMMDD-HHMMSS.sql
make worker
```

The backup includes raw readings, usage intervals, device/address history, friendly names, data-plan settings, worker events, and collection history. Stop the worker during restore so it cannot write into the database concurrently.

The **Download backup** button on the Reports page is a JSON data export for analysis or portability. It is streamed from one consistent snapshot, but there is no import for it: use `make backup` and `make restore` (pg_dump) as the real backup.

## Background ingestion and installation

`make build` creates the Go binaries `fibrex-api`, `fibrex-worker`, `fibrex-users` and `fibrex-migrate` in `api/bin/`, and the production web app in `web/dist/` (run `npm ci` in `web/` first). For a simple local or single-server installation, start the compiled worker in the background:

```sh
make worker-background
make worker-status
tail -f api/logs/fibrexwatch-worker.log
make worker-stop
```

The background target stores its PID in `api/run/fibrexwatch-worker.pid` and appends output to `api/logs/fibrexwatch-worker.log`. It refuses to start a second worker while that PID is active.

The worker also supports one-shot execution directly:

```sh
make worker-once
# or: api/bin/fibrex-worker --once
```
