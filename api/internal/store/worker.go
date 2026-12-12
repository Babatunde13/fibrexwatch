package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

func (s *Store) UpdateWorkerStatus(ctx context.Context, status WorkerStatus) error {
	_, err := s.db.Exec(ctx, `
		insert into worker_status (
			source,instance_id,started_at,heartbeat_at,last_attempt_at,
			last_success_at,last_error,consecutive_failures
		) values ($1,$2,$3,$4,$5,$6,$7,$8)
		on conflict (source) do update set
			instance_id=excluded.instance_id,
			started_at=excluded.started_at,
			heartbeat_at=excluded.heartbeat_at,
			last_attempt_at=excluded.last_attempt_at,
			last_success_at=excluded.last_success_at,
			last_error=excluded.last_error,
			consecutive_failures=excluded.consecutive_failures`, status.Source, status.InstanceID, status.StartedAt, status.HeartbeatAt, status.LastAttemptAt, status.LastSuccessAt, status.LastError, status.ConsecutiveFailures)
	if err != nil {
		return fmt.Errorf("update worker status: %w", err)
	}
	return nil
}

func (s *Store) GetWorkerStatus(ctx context.Context, source string) (*WorkerStatus, error) {
	var status WorkerStatus
	err := s.db.QueryRow(ctx, `
		select
			source,instance_id,started_at,heartbeat_at,last_attempt_at,
			last_success_at,last_error,consecutive_failures
		from worker_status
		where source=$1`, source).Scan(&status.Source, &status.InstanceID, &status.StartedAt, &status.HeartbeatAt, &status.LastAttemptAt, &status.LastSuccessAt, &status.LastError, &status.ConsecutiveFailures)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get worker status: %w", err)
	}
	return &status, nil
}

// CollectionRequestCooldown is the minimum time between a completed on-demand
// collection and the next one for the same source. It protects the ONT's small
// web server from being flooded by repeated "Collect now" requests.
const CollectionRequestCooldown = 30 * time.Second

// CollectionCooldownError reports that an on-demand collection was refused
// because the previous one finished less than CollectionRequestCooldown ago.
type CollectionCooldownError struct {
	RetryAfter time.Duration
}

func (e *CollectionCooldownError) Error() string {
	return fmt.Sprintf("collection requested too recently; retry in %s", e.RetryAfter)
}

// QueuedCollection describes the pending collection request for a source.
// Deduplicated is true when an existing pending request was returned instead
// of inserting a new one.
type QueuedCollection struct {
	ID           int64
	Deduplicated bool
}

// CollectionCooldownRemaining returns how long a caller must wait before a new
// collection may be queued, or zero when lastCompleted is nil or the cooldown
// has elapsed.
func CollectionCooldownRemaining(lastCompleted *time.Time, now time.Time, cooldown time.Duration) time.Duration {
	if lastCompleted == nil {
		return 0
	}
	remaining := lastCompleted.Add(cooldown).Sub(now)
	if remaining <= 0 {
		return 0
	}
	if remaining > cooldown {
		// The completion time is in the future (clock skew); never ask for more than one cooldown.
		return cooldown
	}
	return remaining
}

// QueueCollection returns the existing pending collection request for source,
// or queues a new one. It returns a *CollectionCooldownError when the last
// request completed within CollectionRequestCooldown.
func (s *Store) QueueCollection(ctx context.Context, source string) (QueuedCollection, error) {
	var pendingID *int64
	var lastCompleted *time.Time
	var now time.Time
	err := s.db.QueryRow(ctx, `
		select
			(select id from collection_requests
				where source=$1 and completed_at is null
				order by requested_at limit 1),
			(select max(completed_at) from collection_requests
				where source=$1 and completed_at is not null),
			now()`, source).Scan(&pendingID, &lastCompleted, &now)
	if err != nil {
		return QueuedCollection{}, fmt.Errorf("check collection requests: %w", err)
	}
	if pendingID != nil {
		return QueuedCollection{ID: *pendingID, Deduplicated: true}, nil
	}
	if remaining := CollectionCooldownRemaining(lastCompleted, now, CollectionRequestCooldown); remaining > 0 {
		return QueuedCollection{}, &CollectionCooldownError{RetryAfter: remaining}
	}

	// A concurrent request may have queued one since the check above; the partial
	// unique index turns that into a no-op update, and xmax <> 0 marks the row as
	// pre-existing rather than freshly inserted.
	var queued QueuedCollection
	err = s.db.QueryRow(ctx, `
		insert into collection_requests (source)
		values ($1)
		on conflict (source) where completed_at is null
		do update set requested_at=collection_requests.requested_at
		returning id, xmax <> 0`, source).Scan(&queued.ID, &queued.Deduplicated)
	if err != nil {
		return QueuedCollection{}, fmt.Errorf("queue collection: %w", err)
	}
	return queued, nil
}

func (s *Store) PendingCollectionRequest(ctx context.Context, source string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `
		select id
		from collection_requests
		where source=$1
			and completed_at is null
		order by requested_at
		limit 1`, source).Scan(&id)
	if isNoRows(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("get pending collection request: %w", err)
	}
	return id, nil
}

func (s *Store) CompleteCollectionRequest(ctx context.Context, id int64, collectionErr error) error {
	message := ""
	if collectionErr != nil {
		message = collectionErr.Error()
	}
	_, err := s.db.Exec(ctx, `
		update collection_requests
		set completed_at=now(),
			error=$2
		where id=$1`, id, message)
	if err != nil {
		return fmt.Errorf("complete collection request: %w", err)
	}
	return nil
}

func (s *Store) RecordCollectorEvent(ctx context.Context, eventType, detail string) error {
	return s.RecordCollectorEventAt(ctx, eventType, detail, time.Now())
}

// insertCollectorEventSQL stores an event and tags it with the maintenance window active when
// it occurred, if any. Events carry no source, so a window for any source counts (BUG-22).
const insertCollectorEventSQL = `
	insert into collector_events (occurred_at,event_type,detail,maintenance_window_id)
	values ($1,$2,jsonb_build_object('message',$3::text),
		active_maintenance_window_id(null,$1))`

// RecordCollectorEventAt stores an event that happened at occurredAt.
func (s *Store) RecordCollectorEventAt(ctx context.Context, eventType, detail string, occurredAt time.Time) error {
	_, err := s.db.Exec(ctx, insertCollectorEventSQL, occurredAt, eventType, detail)
	if err != nil {
		return fmt.Errorf("record collector event: %w", err)
	}
	return nil
}

func (s *Store) ListCollectorEvents(ctx context.Context, limit int) ([]CollectorEvent, error) {
	rows, err := s.db.Query(ctx, `
		select id,occurred_at,event_type,
			coalesce(
				nullif(detail->>'message',''),
				case when event_type='counter_reset' then $2::text end,
				''
			),
			maintenance_window_id
		from collector_events
		order by occurred_at desc,id desc
		limit $1`, limit, counterResetMessage)
	if err != nil {
		return nil, fmt.Errorf("list collector events: %w", err)
	}
	defer rows.Close()

	events := make([]CollectorEvent, 0)
	for rows.Next() {
		var event CollectorEvent
		if err := rows.Scan(&event.ID, &event.OccurredAt, &event.EventType, &event.Message,
			&event.MaintenanceWindowID); err != nil {
			return nil, fmt.Errorf("scan collector event: %w", err)
		}
		event.Suppressed = event.MaintenanceWindowID != nil
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collector events: %w", err)
	}
	return events, nil
}

func (s *Store) QueueRouterScan(ctx context.Context, source string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `
		insert into router_scan_requests (source)
		values ($1)
		on conflict (source) where completed_at is null
		do update set requested_at=router_scan_requests.requested_at
		returning id`, source).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("queue router scan: %w", err)
	}
	return id, nil
}

func (s *Store) PendingRouterScan(ctx context.Context, source string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `
		update router_scan_requests
		set started_at=now()
		where id=(
			select id from router_scan_requests
			where source=$1 and completed_at is null
				and (started_at is null or started_at < now()-interval '1 minute')
			order by requested_at limit 1 for update skip locked
		)
		returning id`, source).Scan(&id)
	if isNoRows(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("claim router scan: %w", err)
	}
	return id, nil
}

func (s *Store) CompleteRouterScan(ctx context.Context, id int64, result any, scanErr error) error {
	encoded := []byte(`{}`)
	message := ""
	if scanErr != nil {
		message = scanErr.Error()
	} else {
		var err error
		encoded, err = json.Marshal(result)
		if err != nil {
			return fmt.Errorf("encode router scan: %w", err)
		}
	}
	_, err := s.db.Exec(ctx, `
		update router_scan_requests
		set completed_at=now(),error=$2,result=$3::jsonb
		where id=$1`, id, message, string(encoded))
	if err != nil {
		return fmt.Errorf("complete router scan: %w", err)
	}
	return nil
}

func (s *Store) LatestRouterScan(ctx context.Context, source string) (*RouterScan, error) {
	var scan RouterScan
	err := s.db.QueryRow(ctx, `
		select id,source,requested_at,started_at,completed_at,error,result
		from router_scan_requests where source=$1
		order by requested_at desc limit 1`, source).Scan(
		&scan.ID, &scan.Source, &scan.RequestedAt, &scan.StartedAt,
		&scan.CompletedAt, &scan.Error, &scan.Result,
	)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get latest router scan: %w", err)
	}
	return &scan, nil
}

func (s *Store) ListRouterScans(ctx context.Context, source string, limit int) ([]RouterScan, error) {
	rows, err := s.db.Query(ctx, `
		select id,source,requested_at,started_at,completed_at,error,result
		from router_scan_requests where source=$1
		order by requested_at desc limit $2`, source, limit)
	if err != nil {
		return nil, fmt.Errorf("list router scans: %w", err)
	}
	defer rows.Close()
	scans := make([]RouterScan, 0)
	for rows.Next() {
		var scan RouterScan
		if err := rows.Scan(
			&scan.ID, &scan.Source, &scan.RequestedAt, &scan.StartedAt,
			&scan.CompletedAt, &scan.Error, &scan.Result,
		); err != nil {
			return nil, fmt.Errorf("scan router scan history: %w", err)
		}
		scans = append(scans, scan)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate router scan history: %w", err)
	}
	return scans, nil
}

func (s *Store) QueueDeviceBlock(ctx context.Context, deviceID int64, ssidName string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `
		insert into device_control_requests (device_id,action,ssid_name)
		select id,'block',$2
		from devices
		where id=$1
			and blocked_at is null
		on conflict (device_id,action) where completed_at is null
		do update set requested_at=excluded.requested_at
		returning id`, deviceID, ssidName).Scan(&id)
	if isNoRows(err) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("queue device block: %w", err)
	}
	return id, nil
}

func (s *Store) PendingDeviceControl(ctx context.Context) (*DeviceControlRequest, error) {
	var request DeviceControlRequest
	err := s.db.QueryRow(ctx, `
		update device_control_requests control
		set started_at=now()
		from devices device
		where control.id=(
			select id
			from device_control_requests
			where completed_at is null
				and (started_at is null or started_at < now()-interval '30 seconds')
			order by requested_at
			limit 1
			for update skip locked
		)
			and device.id=control.device_id
		returning
			control.id,device.id,device.mac_address,
			coalesce(device.display_name,device.hostname,device.mac_address),
			control.ssid_name`).Scan(&request.ID, &request.DeviceID, &request.MACAddress, &request.DeviceName, &request.SSIDName)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim device control request: %w", err)
	}
	return &request, nil
}

func (s *Store) CompleteDeviceControl(ctx context.Context, requestID, deviceID int64, controlErr error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin device control completion: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	message := ""
	if controlErr != nil {
		message = controlErr.Error()
	} else if _, err = tx.Exec(ctx, `
		update devices
		set blocked_at=now()
		where id=$1`, deviceID); err != nil {
		return fmt.Errorf("mark device blocked: %w", err)
	}
	if _, err = tx.Exec(ctx, `
		update device_control_requests
		set completed_at=now(),
			error=nullif($2,'')
		where id=$1`, requestID, message); err != nil {
		return fmt.Errorf("complete device control request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit device control completion: %w", err)
	}
	return nil
}
