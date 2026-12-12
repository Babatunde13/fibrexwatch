package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/local/mtn-fibrex/api/internal/router"
)

func (s *Store) RecordConnectionReading(ctx context.Context, source string, reading router.TrafficCounters) error {
	if source == "" {
		return fmt.Errorf("reading source is required")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin reading transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var previous router.TrafficCounters
	err = tx.QueryRow(ctx, `
		select
			recorded_at,
			download_total_bytes,
			upload_total_bytes,
			router_uptime_seconds
		from router_readings
		where collection_status='ok'
			and source=$1
		order by recorded_at desc
		limit 1
		for update`, source).Scan(&previous.RecordedAt, &previous.DownloadBytes, &previous.UploadBytes, &previous.UptimeSeconds)
	if err != nil && !isNoRows(err) {
		return fmt.Errorf("select previous reading: %w", err)
	}

	inserted, err := tx.Exec(ctx, `
		insert into router_readings (
			recorded_at,download_total_bytes,upload_total_bytes,
			router_uptime_seconds,collection_status,source
		) values ($1,$2,$3,$4,'ok',$5)
		on conflict (source,recorded_at) do nothing`, reading.RecordedAt, reading.DownloadBytes, reading.UploadBytes, reading.UptimeSeconds, source)
	if err != nil {
		return fmt.Errorf("insert router reading: %w", err)
	}
	// A duplicate reading for this source was already stored together with its usage
	// interval; recording the interval again would double-count it (BUG-13).
	if inserted.RowsAffected() == 0 {
		return nil
	}

	if !previous.RecordedAt.IsZero() && reading.RecordedAt.After(previous.RecordedAt) {
		delta := router.CalculateDelta(previous, reading, router.DefaultMaxBytesPerSecond)
		estimated := delta.Reset ||
			isEstimatedInterval(reading.RecordedAt.Sub(previous.RecordedAt), s.collectionInterval)
		_, err = tx.Exec(ctx, `
			insert into usage_intervals (
				device_id,started_at,ended_at,download_bytes,
				upload_bytes,estimated,source
			) values (null,$1,$2,$3,$4,$5,$6)`, previous.RecordedAt, reading.RecordedAt, delta.DownloadBytes, delta.UploadBytes, estimated, source)
		if err != nil {
			return fmt.Errorf("insert usage interval: %w", err)
		}
		// Wraps (delta.Wrapped) are expected roughly hourly and get no event; only resets do.
		if delta.Reset {
			detail, err := counterResetEventDetail(source, previous.RecordedAt, reading.RecordedAt)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				insert into collector_events (event_type,detail,maintenance_window_id)
				values ('counter_reset',$1::jsonb,active_maintenance_window_id($2,now()))`,
				string(detail), source)
			if err != nil {
				return fmt.Errorf("insert reset event: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reading transaction: %w", err)
	}
	return nil
}

// RetentionCutoffs holds the instants before which each class of data may be pruned.
type RetentionCutoffs struct {
	// Raw covers readings, collector events and finished worker requests.
	Raw time.Time
	// Reports covers generated usage reports, which are small and kept longer.
	Reports time.Time
}

// PruneResult reports how many rows PruneRawData deleted from each table.
type PruneResult struct {
	DeviceReadings         int64
	RouterReadings         int64
	NetworkQualityReadings int64
	CollectorEvents        int64
	CollectionRequests     int64
	RouterScanRequests     int64
	GeneratedReports       int64
	Alerts                 int64
	AlertAcknowledgements  int64
}

// Total returns the number of rows deleted across all tables.
func (r PruneResult) Total() int64 {
	return r.DeviceReadings + r.RouterReadings + r.NetworkQualityReadings + r.CollectorEvents +
		r.CollectionRequests + r.RouterScanRequests + r.GeneratedReports + r.Alerts +
		r.AlertAcknowledgements
}

// PruneRawData deletes data older than the retention cutoffs in a single transaction.
// The latest 'ok' router reading of every source is always kept so the next reading has a
// counter baseline, the newest generated report per source and frequency is kept so it is
// not regenerated, and pending collection or scan requests are never deleted.
func (s *Store) PruneRawData(ctx context.Context, cutoffs RetentionCutoffs) (PruneResult, error) {
	var result PruneResult
	if cutoffs.Raw.IsZero() || cutoffs.Reports.IsZero() {
		return result, fmt.Errorf("retention cutoffs are required")
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin raw data pruning: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	steps := []struct {
		name   string
		query  string
		before time.Time
		count  *int64
	}{
		{"device readings", `delete from device_readings where recorded_at<$1`, cutoffs.Raw, &result.DeviceReadings},
		{"router readings", `
			delete from router_readings
			where recorded_at<$1
				and id not in (
					select distinct on (source) id
					from router_readings
					where collection_status='ok'
					order by source, recorded_at desc
				)`, cutoffs.Raw, &result.RouterReadings},
		{"network quality readings", `delete from network_quality_readings where recorded_at<$1`, cutoffs.Raw, &result.NetworkQualityReadings},
		{"collector events", `delete from collector_events where occurred_at<$1`, cutoffs.Raw, &result.CollectorEvents},
		{"collection requests", `
			delete from collection_requests
			where completed_at is not null and completed_at<$1`, cutoffs.Raw, &result.CollectionRequests},
		{"router scan requests", `
			delete from router_scan_requests
			where completed_at is not null and completed_at<$1`, cutoffs.Raw, &result.RouterScanRequests},
		// The scheduler regenerates the current period's report whenever it is missing, so the
		// newest report per source and frequency is kept; otherwise a short retention would
		// delete and recreate it every pass.
		{"generated reports", `
			delete from generated_reports
			where generated_at<$1
				and id not in (
					select distinct on (source, frequency) id
					from generated_reports
					order by source, frequency, generated_at desc, id desc
				)`, cutoffs.Reports, &result.GeneratedReports},
		// Open alerts are never pruned, however old they are.
		{"resolved alerts", `delete from alerts where resolved_at<$1`, cutoffs.Raw, &result.Alerts},
		// Acknowledgements have no foreign key to alerts. One whose server-side alert (key
		// "alert:<id>") still exists is kept, or that alert would turn unread again.
		{"alert acknowledgements", `
			delete from alert_acknowledgements
			where read_at<$1
				and not exists (
					select 1 from alerts where 'alert:'||alerts.id=alert_acknowledgements.alert_key
				)`, cutoffs.Raw, &result.AlertAcknowledgements},
	}
	for _, step := range steps {
		tag, err := tx.Exec(ctx, step.query, step.before)
		if err != nil {
			return PruneResult{}, fmt.Errorf("prune %s: %w", step.name, err)
		}
		*step.count = tag.RowsAffected()
	}
	if err := tx.Commit(ctx); err != nil {
		return PruneResult{}, fmt.Errorf("commit raw data pruning: %w", err)
	}
	return result, nil
}
