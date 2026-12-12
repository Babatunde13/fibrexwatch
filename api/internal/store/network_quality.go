package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
)

type NetworkQualityReading struct {
	ID                  int64     `json:"id"`
	RecordedAt          time.Time `json:"recordedAt"`
	GatewayReachable    bool      `json:"gatewayReachable"`
	GatewayLatencyMS    *int      `json:"gatewayLatencyMs"`
	GatewayLossPercent  int       `json:"gatewayLossPercent"`
	InternetReachable   bool      `json:"internetReachable"`
	InternetLatencyMS   *int      `json:"internetLatencyMs"`
	InternetLossPercent int       `json:"internetLossPercent"`
	DNSReachable        bool      `json:"dnsReachable"`
	DNSLatencyMS        *int      `json:"dnsLatencyMs"`
}

// RecordNetworkQuality stores a reading and the events it confirmed in one transaction. The
// alert state is rebuilt from stored readings, so a reading saved without its event would hide
// that event for good.
func (s *Store) RecordNetworkQuality(
	ctx context.Context, source string, reading networkquality.Reading, events []networkquality.Event,
) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			insert into network_quality_readings (
				source,recorded_at,gateway_reachable,gateway_latency_ms,gateway_loss_percent,
				internet_reachable,internet_latency_ms,internet_loss_percent,dns_reachable,dns_latency_ms
			) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			source, reading.RecordedAt, reading.GatewayReachable, reading.GatewayLatencyMS,
			reading.GatewayLossPercent, reading.InternetReachable, reading.InternetLatencyMS,
			reading.InternetLossPercent, reading.DNSReachable, reading.DNSLatencyMS)
		if err != nil {
			return fmt.Errorf("insert network quality reading: %w", err)
		}
		for _, event := range events {
			if _, err := tx.Exec(ctx, insertCollectorEventSQL,
				reading.RecordedAt, event.Type, event.Message); err != nil {
				return fmt.Errorf("record %s event: %w", event.Type, err)
			}
		}
		return nil
	})
}

// RecentNetworkQuality returns the newest limit readings of source, oldest first.
func (s *Store) RecentNetworkQuality(ctx context.Context, source string, limit int) ([]networkquality.Reading, error) {
	rows, err := s.db.Query(ctx, `
		select recorded_at,gateway_reachable,gateway_latency_ms,gateway_loss_percent,
			internet_reachable,internet_latency_ms,internet_loss_percent,dns_reachable,dns_latency_ms
		from network_quality_readings where source=$1 order by recorded_at desc limit $2`, source, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	readings := make([]networkquality.Reading, 0, limit)
	for rows.Next() {
		var reading networkquality.Reading
		if err := rows.Scan(&reading.RecordedAt, &reading.GatewayReachable, &reading.GatewayLatencyMS,
			&reading.GatewayLossPercent, &reading.InternetReachable, &reading.InternetLatencyMS,
			&reading.InternetLossPercent, &reading.DNSReachable, &reading.DNSLatencyMS); err != nil {
			return nil, err
		}
		readings = append(readings, reading)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(readings)
	return readings, nil
}

func (s *Store) NetworkQualityHistory(ctx context.Context, source string, since time.Time) ([]NetworkQualityReading, error) {
	rows, err := s.db.Query(ctx, `
		select id,recorded_at,gateway_reachable,gateway_latency_ms,gateway_loss_percent,
			internet_reachable,internet_latency_ms,internet_loss_percent,dns_reachable,dns_latency_ms
		from network_quality_readings
		where source=$1 and recorded_at >= $2
		order by recorded_at`, source, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	readings := []NetworkQualityReading{}
	for rows.Next() {
		var reading NetworkQualityReading
		if err := rows.Scan(&reading.ID, &reading.RecordedAt, &reading.GatewayReachable,
			&reading.GatewayLatencyMS, &reading.GatewayLossPercent, &reading.InternetReachable,
			&reading.InternetLatencyMS, &reading.InternetLossPercent, &reading.DNSReachable,
			&reading.DNSLatencyMS); err != nil {
			return nil, err
		}
		readings = append(readings, reading)
	}
	return readings, rows.Err()
}
