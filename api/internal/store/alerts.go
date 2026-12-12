package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Alert is one server-side alert. It is open while ResolvedAt is nil.
type Alert struct {
	ID          int64      `json:"id"`
	Source      string     `json:"source"`
	Kind        string     `json:"kind"`
	Severity    string     `json:"severity"`
	Title       string     `json:"title"`
	Message     string     `json:"message"`
	DedupeKey   string     `json:"-"`
	FirstSeenAt time.Time  `json:"firstSeenAt"`
	LastSeenAt  time.Time  `json:"lastSeenAt"`
	ResolvedAt  *time.Time `json:"resolvedAt"`
	// MaintenanceWindowID is the maintenance window that suppressed the alert, if any.
	MaintenanceWindowID *int64 `json:"maintenanceWindowId"`
	// Suppressed alerts are kept for history but never delivered.
	Suppressed bool            `json:"suppressed"`
	Data       json.RawMessage `json:"data"`
}

// NewDevice is a device first seen recently that has not raised an alert yet.
type NewDevice struct {
	ID          int64
	Name        string
	FirstSeenAt time.Time
}

// AlertChanges is one evaluation's effect on the stored alerts, applied atomically.
type AlertChanges struct {
	// Open holds alerts to insert; their ID is ignored.
	Open []Alert
	// Refresh holds already open alerts, identified by ID, with their current content.
	Refresh []Alert
	// Resolve holds the IDs of open alerts to close.
	Resolve []int64
}

// alertBatchLimit bounds the devices and events one evaluation turns into alerts; the rest
// are picked up by the next evaluation.
const alertBatchLimit = 100

const alertColumns = `id,source,kind,severity,title,message,dedupe_key,first_seen_at,last_seen_at,
	resolved_at,maintenance_window_id,suppressed,data`

func scanAlert(row rowScanner, alert *Alert) error {
	return row.Scan(&alert.ID, &alert.Source, &alert.Kind, &alert.Severity, &alert.Title,
		&alert.Message, &alert.DedupeKey, &alert.FirstSeenAt, &alert.LastSeenAt, &alert.ResolvedAt,
		&alert.MaintenanceWindowID, &alert.Suppressed, &alert.Data)
}

// AlertBaseline returns when alerting started for source, recording the current time on the
// first call. Older devices and events never raise alerts.
func (s *Store) AlertBaseline(ctx context.Context, source string) (time.Time, error) {
	if _, err := s.db.Exec(ctx, `
		insert into alert_engine_state (source) values ($1)
		on conflict (source) do nothing`, source); err != nil {
		return time.Time{}, fmt.Errorf("record alert baseline: %w", err)
	}
	var baseline time.Time
	if err := s.db.QueryRow(ctx, `
		select baseline_at from alert_engine_state where source=$1`, source).Scan(&baseline); err != nil {
		return time.Time{}, fmt.Errorf("load alert baseline: %w", err)
	}
	return baseline, nil
}

// OpenAlerts returns every unresolved alert of source.
func (s *Store) OpenAlerts(ctx context.Context, source string) ([]Alert, error) {
	return s.queryAlerts(ctx, `
		select `+alertColumns+` from alerts
		where source=$1 and resolved_at is null order by id`, source)
}

// ListAlerts returns open alerts and those resolved since resolvedSince: open alerts first,
// then newest first.
func (s *Store) ListAlerts(ctx context.Context, source string, resolvedSince time.Time, limit, offset int) ([]Alert, error) {
	return s.queryAlerts(ctx, `
		select `+alertColumns+` from alerts
		where source=$1 and (resolved_at is null or resolved_at>=$2)
		order by (resolved_at is null) desc,id desc
		limit $3 offset $4`, source, resolvedSince, limit, offset)
}

func (s *Store) queryAlerts(ctx context.Context, query string, args ...any) ([]Alert, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query alerts: %w", err)
	}
	alerts, err := collectAlerts(rows)
	if err != nil {
		return nil, fmt.Errorf("read alerts: %w", err)
	}
	return alerts, nil
}

func collectAlerts(rows pgx.Rows) ([]Alert, error) {
	defer rows.Close()
	alerts := []Alert{}
	for rows.Next() {
		var alert Alert
		if err := scanAlert(rows, &alert); err != nil {
			return nil, err
		}
		alerts = append(alerts, alert)
	}
	return alerts, rows.Err()
}

// UnalertedDevices returns devices first seen after since that have no alert yet, oldest
// first. keyPrefix plus the device ID is the alert's dedupe key. Comparing against stored
// alerts, rather than a moving watermark, means a late commit cannot be skipped. The first
// device list ever collected shares one timestamp and is the baseline, so it is left out.
func (s *Store) UnalertedDevices(ctx context.Context, keyPrefix string, since time.Time) ([]NewDevice, error) {
	rows, err := s.db.Query(ctx, `
		select d.id,
			coalesce(nullif(d.display_name,''),nullif(d.hostname,''),d.mac_address),
			d.first_seen_at
		from devices d
		where d.first_seen_at>$2 and d.archived_at is null
			and d.first_seen_at>(select min(first_seen_at) from devices)
			and not exists (select 1 from alerts a where a.dedupe_key=$1::text||d.id)
		order by d.first_seen_at,d.id limit $3`, keyPrefix, since, alertBatchLimit)
	if err != nil {
		return nil, fmt.Errorf("query unalerted devices: %w", err)
	}
	defer rows.Close()
	devices := []NewDevice{}
	for rows.Next() {
		var device NewDevice
		if err := rows.Scan(&device.ID, &device.Name, &device.FirstSeenAt); err != nil {
			return nil, fmt.Errorf("scan unalerted device: %w", err)
		}
		devices = append(devices, device)
	}
	return devices, rows.Err()
}

// UnalertedEvents returns collector events of the given types that occurred after since and
// have no alert yet, oldest first. keyPrefix plus the event ID is the alert's dedupe key.
// A collection_recovered event is skipped when an alert of kind outageKind covered the
// outage, because resolving that alert already reports the recovery. The minute of slack
// covers the event being written shortly after the first new reading, once device data was
// collected. Most events carry no source; one that names another source is left to that
// source's engine.
func (s *Store) UnalertedEvents(
	ctx context.Context, source, keyPrefix, outageKind string, types []string, since time.Time,
) ([]CollectorEvent, error) {
	rows, err := s.db.Query(ctx, `
		select e.id,e.occurred_at,e.event_type,coalesce(e.detail->>'message',''),e.maintenance_window_id
		from collector_events e
		where e.occurred_at>$5 and e.event_type=any($4)
			and coalesce(e.detail->>'source',$1)=$1
			and not exists (select 1 from alerts a where a.dedupe_key=$2::text||e.id)
			and not (e.event_type='collection_recovered' and exists (
				select 1 from alerts a
				where a.source=$1 and a.kind=$3 and a.first_seen_at<=e.occurred_at
					and (a.resolved_at is null or a.resolved_at>=e.occurred_at-interval '1 minute')))
		order by e.id limit $6`, source, keyPrefix, outageKind, types, since, alertBatchLimit)
	if err != nil {
		return nil, fmt.Errorf("query unalerted events: %w", err)
	}
	defer rows.Close()
	events := []CollectorEvent{}
	for rows.Next() {
		var event CollectorEvent
		if err := rows.Scan(&event.ID, &event.OccurredAt, &event.EventType, &event.Message,
			&event.MaintenanceWindowID); err != nil {
			return nil, fmt.Errorf("scan unalerted event: %w", err)
		}
		event.Suppressed = event.MaintenanceWindowID != nil
		events = append(events, event)
	}
	return events, rows.Err()
}

// ApplyAlertChanges stores one evaluation in a single transaction and returns the alerts it
// inserted and resolved. An alert whose dedupe key is already open is not inserted again.
func (s *Store) ApplyAlertChanges(ctx context.Context, changes AlertChanges, now time.Time) (opened, resolved []Alert, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin alert changes: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Resolve first, so a condition that moves to a new alert never overlaps the old one.
	if len(changes.Resolve) > 0 {
		rows, err := tx.Query(ctx, `
			update alerts set resolved_at=$2
			where id=any($1) and resolved_at is null
			returning `+alertColumns, changes.Resolve, now)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve alerts: %w", err)
		}
		if resolved, err = collectAlerts(rows); err != nil {
			return nil, nil, fmt.Errorf("resolve alerts: %w", err)
		}
	}
	for _, alert := range changes.Refresh {
		if _, err := tx.Exec(ctx, `
			update alerts set severity=$2,title=$3,message=$4,data=$5,last_seen_at=$6,
				suppressed=$7,maintenance_window_id=$8
			where id=$1 and resolved_at is null`, alert.ID, alert.Severity, alert.Title, alert.Message,
			alert.Data, now, alert.Suppressed, alert.MaintenanceWindowID); err != nil {
			return nil, nil, fmt.Errorf("refresh alert: %w", err)
		}
	}
	for _, alert := range changes.Open {
		var stored Alert
		err := scanAlert(tx.QueryRow(ctx, `
			insert into alerts (source,kind,severity,title,message,dedupe_key,first_seen_at,
				last_seen_at,maintenance_window_id,suppressed,data)
			values ($1,$2,$3,$4,$5,$6,$7,$7,$8,$9,$10)
			on conflict (dedupe_key) where resolved_at is null do nothing
			returning `+alertColumns, alert.Source, alert.Kind, alert.Severity, alert.Title,
			alert.Message, alert.DedupeKey, now, alert.MaintenanceWindowID, alert.Suppressed,
			alert.Data), &stored)
		if isNoRows(err) {
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("insert alert: %w", err)
		}
		opened = append(opened, stored)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit alert changes: %w", err)
	}
	return opened, resolved, nil
}
