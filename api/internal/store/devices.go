package store

import (
	"context"
	"fmt"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
)

// deviceSummarySelect is the select list and joins shared by ListDevices and
// GetDevice, so both return identical fields. Callers append the where clause
// (and ordering). Columns must stay in step with scanDeviceSummary.
const deviceSummarySelect = `
		select
			d.id,
			d.mac_address,
			coalesce(d.hostname,''),
			coalesce(d.display_name,''),
			coalesce(d.manufacturer,''),
			coalesce(d.owner_name,''),
			coalesce(d.category,''),
			coalesce(host(address.ip_address),''),
			coalesce(d.current_ssid,''),
			coalesce(d.connection_type,''),
			d.first_seen_at,
			d.last_seen_at,
			coalesce(reading.online,false),
			reading.recorded_at,
			d.archived_at,
			d.blocked_at,
			exists(
				select 1
				from device_control_requests control
				where control.device_id=d.id
					and control.action='block'
					and control.completed_at is null
			)
		from devices d
		left join lateral (
			select
				ip_address
			from device_addresses
			where device_id=d.id
			order by last_seen_at desc
			limit 1
		) address on true
		left join lateral (
			select
				online,
				recorded_at
			from device_readings
			where device_id=d.id
			order by recorded_at desc
			limit 1
		) reading on true`

// rowScanner is satisfied by both pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanDeviceSummary(row rowScanner, d *DeviceSummary) error {
	return row.Scan(&d.ID, &d.MACAddress, &d.Hostname, &d.DisplayName, &d.Manufacturer,
		&d.OwnerName, &d.Category, &d.IPAddress, &d.SSIDName, &d.ConnectionType,
		&d.FirstSeenAt, &d.LastSeenAt, &d.Online, &d.StatusAt, &d.ArchivedAt, &d.BlockedAt,
		&d.BlockPending)
}

func (s *Store) ListDevices(ctx context.Context, includeArchived bool, sortBy, direction string) ([]DeviceSummary, error) {
	sortExpressions := map[string]string{
		"name":      "coalesce(nullif(d.display_name,''),nullif(d.hostname,''),d.mac_address)",
		"lastSeen":  "d.last_seen_at",
		"firstSeen": "d.first_seen_at",
		"status":    "coalesce(reading.online,false)",
		"ipAddress": "address.ip_address",
		"owner":     "d.owner_name",
		"category":  "d.category",
		"ssid":      "d.current_ssid",
	}
	sortExpression, ok := sortExpressions[sortBy]
	if !ok {
		return nil, fmt.Errorf("unsupported device sort %q", sortBy)
	}
	if direction != "asc" && direction != "desc" {
		return nil, fmt.Errorf("unsupported device sort direction %q", direction)
	}
	query := deviceSummarySelect + fmt.Sprintf(`
		where ($1 or d.archived_at is null)
		order by d.archived_at nulls first,%s %s nulls last,d.id asc`,
		sortExpression, direction)
	rows, err := s.db.Query(ctx, query, includeArchived)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer rows.Close()
	devices := make([]DeviceSummary, 0)
	for rows.Next() {
		var d DeviceSummary
		if err := scanDeviceSummary(rows, &d); err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read devices: %w", err)
	}
	return devices, nil
}

// GetDevice returns one device, archived or not, with the same computed fields
// as ListDevices. It returns nil, nil when no device has the given id.
func (s *Store) GetDevice(ctx context.Context, id int64) (*DeviceSummary, error) {
	var d DeviceSummary
	err := scanDeviceSummary(s.db.QueryRow(ctx, deviceSummarySelect+`
		where d.id=$1`, id), &d)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get device: %w", err)
	}
	return &d, nil
}

func (s *Store) DeviceAddresses(ctx context.Context, id int64) ([]DeviceAddress, error) {
	rows, err := s.db.Query(ctx, `
		select
			host(ip_address),
			first_seen_at,
			last_seen_at
		from device_addresses
		where device_id=$1
		order by last_seen_at desc`, id)
	if err != nil {
		return nil, fmt.Errorf("query device addresses: %w", err)
	}
	defer rows.Close()
	items := make([]DeviceAddress, 0)
	for rows.Next() {
		var item DeviceAddress
		if err := rows.Scan(&item.IPAddress, &item.FirstSeenAt, &item.LastSeenAt); err != nil {
			return nil, fmt.Errorf("scan device address: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
func (s *Store) UpdateDeviceMetadata(ctx context.Context, id int64, displayName, ownerName, category string) (bool, error) {
	command, err := s.db.Exec(ctx, `
		update devices
		set display_name=nullif($2,''),
			owner_name=nullif($3,''),
			category=nullif($4,'')
		where id=$1`, id, displayName, ownerName, category)
	if err != nil {
		return false, fmt.Errorf("update device metadata: %w", err)
	}
	return command.RowsAffected() == 1, nil
}

func (s *Store) ArchiveDevice(ctx context.Context, id int64) (bool, error) {
	command, err := s.db.Exec(ctx, `
		update devices
		set archived_at=coalesce(archived_at,now())
		where id=$1`, id)
	if err != nil {
		return false, fmt.Errorf("archive device: %w", err)
	}
	return command.RowsAffected() == 1, nil
}

func (s *Store) RestoreDevice(ctx context.Context, id int64) (bool, error) {
	command, err := s.db.Exec(ctx, `
		update devices
		set archived_at=null
		where id=$1`, id)
	if err != nil {
		return false, fmt.Errorf("restore device: %w", err)
	}
	return command.RowsAffected() == 1, nil
}

func (s *Store) DeleteDevice(ctx context.Context, id int64) (bool, error) {
	command, err := s.db.Exec(ctx, `
		delete from devices
		where id=$1
			and archived_at is not null`, id)
	if err != nil {
		return false, fmt.Errorf("delete device: %w", err)
	}
	return command.RowsAffected() == 1, nil
}

// deviceHistorySQL summarizes one device's presence per local day. Parameters: device id,
// range start, range end (exclusive), time zone, and the longest gap in seconds that one
// online sample may stand for.
//
// device_readings holds online samples plus offline rows only around transitions (older
// data has an offline row per poll), so the number of polls, the denominator for coverage,
// comes from successful router readings taken since the device was first seen.
//
// The samples include the last one before the range: it tells whether a range that starts
// online continues an earlier session, and covers the time up to the first sample inside.
// Each online sample counts as online until the next sample, or until now for the newest,
// but for no longer than the cap, so worker downtime does not count as online time. These
// spans are clipped to the range and split where they cross local midnight. The cap must stay
// well below a day, so that a span touches at most two local days (see maxOnlineSampleSpan).
const deviceHistorySQL = `
		with samples as (
			select
				recorded_at,
				online,
				lag(online,1,false) over (order by recorded_at) as previously_online,
				lead(recorded_at,1,now()) over (order by recorded_at) as next_at
			from (
				(
					select recorded_at,online
					from device_readings
					where device_id=$1 and recorded_at<$2
					order by recorded_at desc
					limit 1
				)
				union all
				select recorded_at,online
				from device_readings
				where device_id=$1 and recorded_at>=$2 and recorded_at<$3
			) as ranged
		),
		sample_days as (
			select
				date_trunc('day',recorded_at at time zone $4)::date as day,
				min(recorded_at) as first_at,
				max(recorded_at) as last_at,
				count(*) filter (where online) as online_samples,
				count(*) as samples,
				count(*) filter (where online and not previously_online) as sessions
			from samples
			where recorded_at>=$2
			group by 1
		),
		spans as (
			select
				lo,
				hi,
				date_trunc('day',lo at time zone $4) as first_day,
				date_trunc('day',hi at time zone $4) as last_day
			from (
				select
					greatest(recorded_at,$2) as lo,
					least(next_at,recorded_at+make_interval(secs => $5),$3) as hi
				from samples
				where online
			) as clipped
			where hi>lo
		),
		pieces as (
			select first_day::date as day,extract(epoch from hi-lo) as seconds
			from spans
			where first_day=last_day
			union all
			select
				d.day::date,
				extract(epoch from least(hi,(d.day+interval '1 day') at time zone $4)
					- greatest(lo,d.day at time zone $4))
			from spans
			cross join lateral (values (first_day),(last_day)) as d(day)
			where first_day<>last_day
		),
		online_days as (
			select day,round(sum(seconds))::bigint as seconds
			from pieces
			group by 1
		),
		poll_days as (
			select
				date_trunc('day',r.recorded_at at time zone $4)::date as day,
				min(r.recorded_at) as first_at,
				max(r.recorded_at) as last_at,
				count(*) as polls
			from router_readings r
			join devices d on d.id=$1
			where r.collection_status='ok'
				and r.recorded_at >= greatest($2,d.first_seen_at)
				and r.recorded_at < $3
			group by 1
		)
		select
			coalesce(s.day,p.day),
			least(s.first_at,p.first_at),
			greatest(s.last_at,p.last_at),
			coalesce(s.online_samples,0),
			greatest(coalesce(s.samples,0),coalesce(p.polls,0)),
			coalesce(s.sessions,0),
			coalesce(o.seconds,0)
		from sample_days s
		full join poll_days p on p.day=s.day
		left join online_days o on o.day=coalesce(s.day,p.day)
		order by 1`

// maxOnlineSampleSpan bounds the online time one sample may stand for when the collection
// interval is very long; deviceHistorySQL relies on it being well below a day.
const maxOnlineSampleSpan = 12 * time.Hour

// DeviceHistory returns the device's daily presence in [start, end), by local day.
func (s *Store) DeviceHistory(ctx context.Context, id int64, timezone string, start, end time.Time) ([]DeviceHistoryDay, error) {
	sampleSpan := min(estimatedGapThreshold(s.collectionInterval), maxOnlineSampleSpan)
	rows, err := s.db.Query(ctx, deviceHistorySQL, id, start, end, timezone, sampleSpan.Seconds())
	if err != nil {
		return nil, fmt.Errorf("query device history: %w", err)
	}
	defer rows.Close()
	items := make([]DeviceHistoryDay, 0)
	for rows.Next() {
		var item DeviceHistoryDay
		if err := rows.Scan(&item.Date, &item.FirstSeenAt, &item.LastSeenAt, &item.OnlineSamples, &item.TotalSamples, &item.OnlineSessions, &item.OnlineSeconds); err != nil {
			return nil, fmt.Errorf("scan device history: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) DeviceUsageHistory(ctx context.Context, id int64, timezone string, start, end time.Time) ([]DeviceUsageDay, error) {
	// Bytes are split across days in proportion to time, as for connection usage (BUG-11).
	query := `
		select bucket::date,download_bytes,upload_bytes,reading_count
		from (` + usageBucketsSQL("day", "device_id=$1") + `) as daily
		order by 1`
	rows, err := s.db.Query(ctx, query, id, start, end, timezone)
	if err != nil {
		return nil, fmt.Errorf("query device usage history: %w", err)
	}
	defer rows.Close()
	items := []DeviceUsageDay{}
	for rows.Next() {
		var item DeviceUsageDay
		if err := rows.Scan(&item.Date, &item.DownloadBytes, &item.UploadBytes, &item.ReadingCount); err != nil {
			return nil, fmt.Errorf("scan device usage history: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

type devicePresenceSample struct {
	RecordedAt time.Time
	Online     bool
}

func (s *Store) DevicePresenceTimeline(ctx context.Context, id int64, start, end time.Time) ([]DevicePresenceEvent, error) {
	var knownOnlineBefore bool
	if err := s.db.QueryRow(ctx, `
		select exists(select 1 from device_readings where device_id=$1 and recorded_at<$2 and online)`,
		id, start).Scan(&knownOnlineBefore); err != nil {
		return nil, fmt.Errorf("query prior device presence: %w", err)
	}
	rows, err := s.db.Query(ctx, `
		with samples as (
			(select recorded_at,online from device_readings
			 where device_id=$1 and recorded_at<$2 order by recorded_at desc limit 1)
			union all
			(select recorded_at,online from device_readings
			 where device_id=$1 and recorded_at>=$2 and recorded_at<$3)
		)
		select recorded_at,online from samples order by recorded_at`, id, start, end)
	if err != nil {
		return nil, fmt.Errorf("query device presence samples: %w", err)
	}
	defer rows.Close()
	samples := []devicePresenceSample{}
	for rows.Next() {
		var sample devicePresenceSample
		if err := rows.Scan(&sample.RecordedAt, &sample.Online); err != nil {
			return nil, fmt.Errorf("scan device presence sample: %w", err)
		}
		samples = append(samples, sample)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return derivePresenceEvents(samples, knownOnlineBefore, start), nil
}

func derivePresenceEvents(samples []devicePresenceSample, knownOnline bool, rangeStart time.Time) []DevicePresenceEvent {
	const stableSamples = 2
	events := []DevicePresenceEvent{}
	stableKnown := false
	stableOnline := false
	candidateOnline := false
	candidateCount := 0
	var candidateAt time.Time

	for _, sample := range samples {
		if !stableKnown || sample.Online != stableOnline {
			if candidateCount == 0 || candidateOnline != sample.Online {
				candidateOnline = sample.Online
				candidateCount = 1
				candidateAt = sample.RecordedAt
			} else {
				candidateCount++
			}
			if candidateCount < stableSamples {
				continue
			}
			wasKnown := stableKnown
			stableKnown = true
			stableOnline = candidateOnline
			candidateCount = 0
			if candidateAt.Before(rangeStart) {
				if stableOnline {
					knownOnline = true
				}
				continue
			}
			if stableOnline {
				eventType := "joined"
				if knownOnline || wasKnown {
					eventType = "returned"
				}
				events = append(events, DevicePresenceEvent{OccurredAt: candidateAt, EventType: eventType})
				knownOnline = true
			} else if wasKnown || knownOnline {
				events = append(events, DevicePresenceEvent{OccurredAt: candidateAt, EventType: "disconnected"})
			}
			continue
		}
		candidateCount = 0
	}
	return events
}
func (s *Store) RecordDevices(ctx context.Context, devices []router.Device, recordedAt time.Time) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin device transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	onlineIDs := make([]int64, 0, len(devices))
	for _, device := range devices {
		var id int64
		// The ONT also lists devices it remembers but that are offline. Only an
		// online device refreshes last_seen_at or comes back from the archive, so
		// "last seen" stays at the last time it was really connected and a user
		// can archive a device the ONT still remembers. last_seen_at is NOT NULL,
		// so a device first discovered while offline starts at recordedAt (equal
		// to first_seen_at, i.e. when we first learned of it); the adapter's
		// LastSeen is the poll time too, so it would carry no extra information.
		err := tx.QueryRow(ctx, `
			insert into devices (
				mac_address,hostname,current_ssid,connection_type,first_seen_at,last_seen_at
			) values ($1,nullif($2,''),nullif($3,''),nullif($4,''),$5,$5)
			on conflict (mac_address) do update set
				hostname=coalesce(nullif(excluded.hostname,''),devices.hostname),
				current_ssid=coalesce(nullif(excluded.current_ssid,''),devices.current_ssid),
				connection_type=coalesce(nullif(excluded.connection_type,''),devices.connection_type),
				last_seen_at=case
					when $6::boolean then greatest(devices.last_seen_at,excluded.last_seen_at)
					else devices.last_seen_at
				end,
				archived_at=case when $6::boolean then null else devices.archived_at end
			returning id`, device.MACAddress, device.Hostname, device.SSIDName,
			device.ConnectionType, recordedAt, device.Online).Scan(&id)
		if err != nil {
			return fmt.Errorf("upsert device: %w", err)
		}
		if device.IPAddress != "" {
			// An offline device's IP may be a stale lease, so it neither refreshes
			// an address's last_seen_at nor adds a new address that would outrank
			// the device's current one. It is kept only when the device has no
			// address recorded yet.
			if _, err = tx.Exec(ctx, `
				insert into device_addresses (device_id,ip_address,first_seen_at,last_seen_at)
				select $1,$2,$3,$3
				where $4::boolean
					or not exists (select 1 from device_addresses where device_id=$1)
				on conflict (device_id,ip_address)
				do update set last_seen_at=case
					when $4::boolean
						then greatest(device_addresses.last_seen_at,excluded.last_seen_at)
					else device_addresses.last_seen_at
				end`, id, device.IPAddress, recordedAt, device.Online); err != nil {
				return fmt.Errorf("upsert device address: %w", err)
			}
		}
		if !device.Online {
			continue
		}
		onlineIDs = append(onlineIDs, id)
		if _, err = tx.Exec(ctx, `
			insert into device_readings (device_id,recorded_at,online)
			values ($1,$2,true)
			on conflict (device_id,recorded_at)
			do update set online=true`, id, recordedAt); err != nil {
			return fmt.Errorf("insert device reading: %w", err)
		}
	}
	// Offline is stored only around transitions, so the table no longer grows
	// with every device ever seen times every poll. A device that is absent or
	// offline now gets an offline row only while one of its two latest readings
	// is online: the poll it goes offline and the one after. Two rows keep the
	// two-sample debounce in derivePresenceEvents working, and a device already
	// offline for two polls (including archived and long-gone ones) gets
	// nothing. Archived devices are not skipped outright, so one archived while
	// online still gets its closing rows instead of showing online forever.
	if _, err = tx.Exec(ctx, `
		insert into device_readings (device_id,recorded_at,online)
		select d.id,$1,false
		from devices d
		cross join lateral (
			select bool_or(recent.online) as recently_online
			from (
				select online
				from device_readings
				where device_id=d.id and recorded_at<=$1
				order by recorded_at desc
				limit 2
			) recent
		) latest
		where latest.recently_online
			and d.id <> all($2::bigint[])
		on conflict (device_id,recorded_at)
		do update set online=false`, recordedAt, onlineIDs); err != nil {
		return fmt.Errorf("mark devices offline: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit device transaction: %w", err)
	}
	return nil
}

// RecordDeviceCounters stores cumulative per-client counters and converts them into usage
// intervals. Adapters without this capability never call it.
//
// snapshotAt is the timestamp passed to RecordDevices in the same poll. Counters are only
// added to the reading stored there and never create one, because a row of their own would
// be an extra presence sample. A device without a reading at snapshotAt (offline, or its
// device list failed) is skipped; its next stored counters cover the skipped time.
func (s *Store) RecordDeviceCounters(ctx context.Context, source string, counters []router.DeviceTrafficCounters, snapshotAt time.Time) error {
	// PostgreSQL keeps microseconds. Without this, a retry would look newer than the stored
	// snapshot by its lost nanoseconds and insert an empty usage interval, which fails.
	snapshotAt = snapshotAt.Truncate(time.Microsecond)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin device counter transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, counter := range counters {
		var deviceID int64
		if err := tx.QueryRow(ctx, `select id from devices where mac_address=$1`, counter.MACAddress).Scan(&deviceID); err != nil {
			if isNoRows(err) {
				continue
			}
			return fmt.Errorf("find counter device: %w", err)
		}
		var previous router.TrafficCounters
		err := tx.QueryRow(ctx, `
			select recorded_at,download_total_bytes,upload_total_bytes
			from device_readings
			where device_id=$1 and download_total_bytes is not null and upload_total_bytes is not null
			order by recorded_at desc limit 1 for update`, deviceID).
			Scan(&previous.RecordedAt, &previous.DownloadBytes, &previous.UploadBytes)
		if err != nil && !isNoRows(err) {
			return fmt.Errorf("select previous device counter: %w", err)
		}
		hasPrevious := err == nil
		// A retried snapshot is already stored together with its usage interval.
		if hasPrevious && !snapshotAt.After(previous.RecordedAt) {
			continue
		}
		updated, err := tx.Exec(ctx, `
			update device_readings
			set download_total_bytes=$3,upload_total_bytes=$4
			where device_id=$1 and recorded_at=$2`, deviceID, snapshotAt, counter.DownloadBytes, counter.UploadBytes)
		if err != nil {
			return fmt.Errorf("store device counter: %w", err)
		}
		if updated.RowsAffected() == 0 || !hasPrevious {
			continue
		}
		current := router.TrafficCounters{
			RecordedAt: snapshotAt, DownloadBytes: counter.DownloadBytes, UploadBytes: counter.UploadBytes,
		}
		delta, estimated := deviceCounterUsage(previous, current, s.collectionInterval)
		if _, err := tx.Exec(ctx, `
			insert into usage_intervals
				(device_id,started_at,ended_at,download_bytes,upload_bytes,estimated,source)
			values ($1,$2,$3,$4,$5,$6,$7)`, deviceID, previous.RecordedAt, snapshotAt, delta.DownloadBytes, delta.UploadBytes, estimated, source); err != nil {
			return fmt.Errorf("insert device usage interval: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit device counter transaction: %w", err)
	}
	return nil
}

// deviceCounterUsage converts two cumulative device readings into interval usage with the
// same wrap and reset rules as the connection counters, and reports whether it is an
// estimate. That is the case after a gap, and after a reset, where traffic before the reset
// is lost. Resets get no collector event: a router may restart a client's counters on every
// reconnect, and a counter_reset event also raises a router-wide alert.
func deviceCounterUsage(previous, current router.TrafficCounters, interval time.Duration) (router.Delta, bool) {
	delta := router.CalculateDelta(previous, current, router.DefaultMaxBytesPerSecond)
	elapsed := current.RecordedAt.Sub(previous.RecordedAt)
	return delta, delta.Reset || isEstimatedInterval(elapsed, interval)
}
