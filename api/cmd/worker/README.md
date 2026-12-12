# Ingestion worker

`worker` is the only FibreXWatch process that connects to the router. It periodically reads WAN counters and connected-device snapshots, converts cumulative counters into usage intervals, and writes the results to PostgreSQL.

## Start it

Run continuously from the repository root:

```sh
make worker
```

Run one collection cycle and exit:

```sh
make worker-once
```

Run it in the complete container stack:

```sh
docker compose up -d worker
docker compose logs -f worker
```

Important settings are `DATABASE_URL`, `ROUTER_ADAPTER`, `ROUTER_ADDRESS`, `ROUTER_USERNAME`, `ROUTER_PASSWORD`, `COLLECTION_INTERVAL`, `NETWORK_QUALITY_INTERVAL`, `NETWORK_QUALITY_TARGETS`, `NETWORK_QUALITY_DNS_SERVER`, `RAW_RETENTION_DAYS`, `REPORT_RETENTION_DAYS`, and the optional `ALERT_WEBHOOK_URL`. Network-quality checks run every five minutes by default and use bounded TCP and DNS probes independently of router usage collection. See `docs/HUAWEI.md` for the Huawei-specific settings.

Network-quality numbers are TCP connect times and connection failure rates seen from the worker host, not ICMP latency or packet loss. The internet counts as down only when every target fails, and an alert needs three bad checks in a row (two good ones to clear), so about 10 to 15 minutes at the default interval. The host's own link is part of every result: run the worker on a wired machine, otherwise Wi-Fi problems look like ISP problems.

The worker obtains a PostgreSQL advisory lock at startup. A second worker using the same database exits instead of producing duplicate readings. It removes old data at startup and then once every 24 hours:

- `RAW_RETENTION_DAYS` (default 90) applies to router, device and network-quality readings, collector events, and completed collection and scan requests. The latest successful router reading of each source is always kept so the next reading has a counter baseline, and pending requests are never removed.
- `REPORT_RETENTION_DAYS` (default 365) applies to generated weekly and monthly reports. The newest report of each frequency is always kept so the scheduler does not regenerate it.

Usage intervals, devices and settings are not pruned.

`ROUTER_ADAPTER=simulated` is useful for testing. `ROUTER_ADAPTER=huawei-web` requires valid router credentials and network reachability from the worker host or container.

With `huawei-web`, the continuous worker waits for the ONT instead of exiting when it is unreachable or refuses the login, which is normal after a power cut because the host usually boots first. It retries with exponential backoff from 5 seconds up to 5 minutes and keeps its `worker_status` heartbeat fresh, with the reason in the status's last error, so the UI shows it as waiting rather than offline. Logins are paced to avoid the firmware's login lockout: at most one attempt per minute, a 15-minute pause after the ONT explicitly rejects the credentials (or a person holds its single admin session), and a 2-minute pause after an ambiguous failure such as an error status while the ONT boots. These pauses also apply when a session is renewed during normal running; a paused cycle is reported as a collection failure. `make worker-once` does not wait and fails on the first error.

The worker handles `SIGINT` and `SIGTERM` and stops after the active collection operation finishes.
