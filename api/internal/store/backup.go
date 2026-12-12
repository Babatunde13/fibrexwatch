package store

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
)

// backupFlushRows is how many rows are written between explicit flushes, so a
// large table reaches the client steadily instead of in one burst at the end.
const backupFlushRows = 1000

type backupQuery struct {
	name  string
	query string
	args  []any
}

// Each query returns one json value per row, in a stable order, so the export
// can be streamed row by row without aggregating a table in memory.
func backupQueries(source string) []backupQuery {
	return []backupQuery{
		{"routerReadings", `select row_to_json(export_row) from (select id,recorded_at,download_total_bytes,upload_total_bytes,router_uptime_seconds,collection_status,source from router_readings where source=$1 order by recorded_at,id) export_row`, []any{source}},
		{"usageIntervals", `select row_to_json(export_row) from (select id,device_id,started_at,ended_at,download_bytes,upload_bytes,estimated,source from usage_intervals where source=$1 order by ended_at,id) export_row`, []any{source}},
		{"devices", `select row_to_json(export_row) from (select id,mac_address,hostname,display_name,manufacturer,owner_name,category,first_seen_at,last_seen_at,archived_at,blocked_at,current_ssid,connection_type from devices order by id) export_row`, nil},
		{"deviceAddresses", `select row_to_json(export_row) from (select id,device_id,host(ip_address) as ip_address,first_seen_at,last_seen_at from device_addresses order by id) export_row`, nil},
		{"deviceReadings", `select row_to_json(export_row) from (select id,device_id,recorded_at,download_total_bytes,upload_total_bytes,online from device_readings order by recorded_at,id) export_row`, nil},
		{"collectorEvents", `select row_to_json(export_row) from (select id,occurred_at,event_type,detail from collector_events order by occurred_at,id) export_row`, nil},
		{"dataPlanSettings", `select row_to_json(export_row) from (select allowance_bytes,billing_day,alert_thresholds,updated_at from data_plan_settings where id=1) export_row`, nil},
		{"reportScheduleSettings", `select row_to_json(export_row) from (select frequency,weekday,month_day,updated_at from report_schedule_settings where id=1) export_row`, nil},
		{"generatedReports", `select row_to_json(export_row) from (select id,source,frequency,period_start,period_end,download_bytes,upload_bytes,reading_count,report_data,generated_at from generated_reports where source=$1 order by period_end,id) export_row`, []any{source}},
		{"networkQualityReadings", `select row_to_json(export_row) from (select id,source,recorded_at,gateway_reachable,gateway_latency_ms,gateway_loss_percent,internet_reachable,internet_latency_ms,internet_loss_percent,dns_reachable,dns_latency_ms from network_quality_readings where source=$1 order by recorded_at,id) export_row`, []any{source}},
	}
}

// BackupHeader is the metadata written before the tables in a JSON export.
type BackupHeader struct {
	SchemaVersion int       `json:"schemaVersion"`
	GeneratedAt   time.Time `json:"generatedAt"`
	Source        string    `json:"source"`
	Timezone      string    `json:"timezone"`
}

// backupRows is the subset of pgx.Rows the streaming writer needs. Each row
// holds a single json column.
type backupRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// backupFlusher is implemented by writers that can push buffered bytes to the
// client, such as an HTTP response adapter.
type backupFlusher interface {
	Flush() error
}

// ExportBackup streams user-owned operational data as one JSON document to w.
// Authentication, sessions, router credentials, and pending control requests
// are excluded. All tables are read in one REPEATABLE READ, READ ONLY
// transaction so they are consistent with each other, and rows are written one
// at a time so memory stays bounded regardless of table size.
//
// This is a data export, not a restorable backup: use `make backup` and
// `make restore` (pg_dump) for that.
func (s *Store) ExportBackup(ctx context.Context, w io.Writer, header BackupHeader, source string) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("export backup: begin snapshot: %w", err)
	}
	// The transaction is read-only, so rollback is the normal way to end it.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	open := func(item backupQuery) (backupRows, error) {
		return tx.Query(ctx, item.query, item.args...)
	}
	return writeBackupJSON(w, header, backupQueries(source), open)
}

// writeBackupJSON writes {"schemaVersion":..,...,"tables":{"name":[row,...],...}}
// to w, pulling rows from open for each query in order.
func writeBackupJSON(
	w io.Writer, header BackupHeader, queries []backupQuery,
	open func(backupQuery) (backupRows, error),
) error {
	out := bufio.NewWriterSize(w, 32*1024)
	flush := func() error {
		if err := out.Flush(); err != nil {
			return err
		}
		if flusher, ok := w.(backupFlusher); ok {
			return flusher.Flush()
		}
		return nil
	}

	encodedHeader, err := json.Marshal(header)
	if err != nil {
		return fmt.Errorf("export backup: encode header: %w", err)
	}
	// Reopen the header object so the tables can be appended to it.
	_, _ = out.Write(encodedHeader[:len(encodedHeader)-1])
	_, _ = out.WriteString(`,"tables":{`)

	for index, item := range queries {
		if index > 0 {
			_ = out.WriteByte(',')
		}
		name, _ := json.Marshal(item.name)
		_, _ = out.Write(name)
		_, _ = out.WriteString(`:[`)
		if err := writeBackupTable(out, item, open, flush); err != nil {
			return err
		}
		_ = out.WriteByte(']')
	}
	_, _ = out.WriteString("}}\n")
	if err := flush(); err != nil {
		return fmt.Errorf("export backup: write: %w", err)
	}
	return nil
}

// writeBackupTable writes the comma-separated rows of one table. bufio.Writer
// keeps the first write error, so per-write errors are checked at each flush.
func writeBackupTable(
	out *bufio.Writer, item backupQuery,
	open func(backupQuery) (backupRows, error), flush func() error,
) error {
	rows, err := open(item)
	if err != nil {
		return fmt.Errorf("export backup %s: %w", item.name, err)
	}
	defer rows.Close()

	var row []byte
	count := 0
	for rows.Next() {
		if err := rows.Scan(&row); err != nil {
			return fmt.Errorf("export backup %s: scan: %w", item.name, err)
		}
		if count > 0 {
			_ = out.WriteByte(',')
		}
		_, _ = out.Write(row)
		count++
		if count%backupFlushRows == 0 {
			if err := flush(); err != nil {
				return fmt.Errorf("export backup %s: write: %w", item.name, err)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("export backup %s: %w", item.name, err)
	}
	if err := flush(); err != nil {
		return fmt.Errorf("export backup %s: write: %w", item.name, err)
	}
	return nil
}
