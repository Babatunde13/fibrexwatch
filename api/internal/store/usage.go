package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// legacyEstimatedThreshold is the gap above which an interval was always treated as
// estimated before the threshold followed the configured collection interval.
const legacyEstimatedThreshold = 2 * time.Minute

// activeDeviceStaleness is how many collection intervals a device's latest online reading
// stays current for the active-device count. Online devices get a row every poll, so three
// polls tolerates a slow or failed collection without dropping them.
const activeDeviceStaleness = 3

// SetCollectionInterval tells the store the configured polling interval, so that usage
// intervals much longer than one poll are flagged as estimated. Call it once after Open,
// before readings are recorded; a zero interval keeps the legacy two-minute threshold.
func (s *Store) SetCollectionInterval(interval time.Duration) {
	s.collectionInterval = interval
}

// estimatedGapThreshold returns the elapsed time above which a usage interval is treated
// as an estimate rather than one regular poll: 2.5 polls, which tolerates scheduling
// jitter and one slow collection without flagging it.
func estimatedGapThreshold(interval time.Duration) time.Duration {
	if interval <= 0 {
		return legacyEstimatedThreshold
	}
	return interval * 5 / 2
}

// isEstimatedInterval reports whether an interval of the given length spans a gap
// (missed polls, sleep, outage) for the given collection interval.
func isEstimatedInterval(elapsed, interval time.Duration) bool {
	return elapsed > estimatedGapThreshold(interval)
}

// usageBucketsSQL returns a query that sums usage_intervals into calendar buckets of the
// given unit (hour, day, week or month) in the time zone $4, restricted to the window
// ($2, $3] and to rows matching ownerFilter, which may reference $1.
//
// Bytes are attributed to buckets in proportion to time, so a long gap (laptop sleep,
// outage) is spread over the hours or days it covers instead of landing in the bucket of
// the next reading. Intervals inside a single bucket and inside the window take a cheap
// path with no series expansion; only intervals that cross a bucket or window boundary
// are split with generate_series over the bucket starts.
//
// Rounding: a piece receives floor(bytes*t_end/d) - floor(bytes*t_start/d), where t_start
// and t_end are the piece's offsets from the interval start and d is the interval length.
// The pieces of one interval are contiguous, so this telescopes: an interval inside the
// window is split into whole bytes that sum exactly to its total, and a clipped interval
// loses less than one byte. Each interval is counted once, in the bucket holding its end.
// The result columns are bucket, download, upload and reading count, ordered by bucket.
func usageBucketsSQL(unit, ownerFilter string) string {
	return fmt.Sprintf(`
		with iv as (
			select
				started_at,
				ended_at,
				download_bytes::numeric as down,
				upload_bytes::numeric as up,
				extract(epoch from ended_at-started_at)::numeric as seconds,
				date_trunc('%[1]s',started_at at time zone $4) as first_bucket,
				date_trunc('%[1]s',ended_at at time zone $4) as last_bucket
			from usage_intervals
			where %[2]s
				and ended_at>$2
				and started_at<$3
		),
		pieces as (
			select last_bucket as bucket, down, up, 1 as readings
			from iv
			where first_bucket=last_bucket and started_at>=$2 and ended_at<=$3
			union all
			select
				b.bucket,
				floor(iv.down*extract(epoch from w.hi-iv.started_at)::numeric/iv.seconds)
					- floor(iv.down*extract(epoch from w.lo-iv.started_at)::numeric/iv.seconds),
				floor(iv.up*extract(epoch from w.hi-iv.started_at)::numeric/iv.seconds)
					- floor(iv.up*extract(epoch from w.lo-iv.started_at)::numeric/iv.seconds),
				(iv.ended_at=w.hi)::int
			from iv
			cross join lateral generate_series(
				iv.first_bucket,iv.last_bucket,interval '1 %[1]s'
			) as b(bucket)
			cross join lateral (
				select
					greatest(iv.started_at,b.bucket at time zone $4,$2) as lo,
					least(iv.ended_at,(b.bucket+interval '1 %[1]s') at time zone $4,$3) as hi
			) as w
			where not (iv.first_bucket=iv.last_bucket and iv.started_at>=$2 and iv.ended_at<=$3)
				and w.hi>w.lo
		)
		select
			bucket,
			coalesce(sum(down),0)::bigint as download_bytes,
			coalesce(sum(up),0)::bigint as upload_bytes,
			sum(readings)::bigint as reading_count
		from pieces
		group by bucket
		order by bucket`, unit, ownerFilter)
}

// routerUsageFilter selects the whole-connection intervals of the source in $1.
const routerUsageFilter = "device_id is null and source=$1"

// ErrInvalidGranularity reports a usage history granularity other than hour, day, week or
// month. It is caller error; check for it with errors.Is.
var ErrInvalidGranularity = errors.New("unsupported usage granularity")

// UsageHistory returns connection usage per calendar bucket of the given granularity. It
// returns an error wrapping ErrInvalidGranularity when the granularity is not supported.
func (s *Store) UsageHistory(ctx context.Context, source, timezone, granularity string, start, end time.Time) ([]UsagePoint, error) {
	unit := map[string]string{"hour": "hour", "day": "day", "week": "week", "month": "month"}[granularity]
	if unit == "" {
		return nil, fmt.Errorf("%w %q", ErrInvalidGranularity, granularity)
	}
	rows, err := s.db.Query(ctx, usageBucketsSQL(unit, routerUsageFilter), source, start, end, timezone)
	if err != nil {
		return nil, fmt.Errorf("query usage history: %w", err)
	}
	defer rows.Close()
	items := make([]UsagePoint, 0)
	for rows.Next() {
		var item UsagePoint
		if err := rows.Scan(&item.Period, &item.DownloadBytes, &item.UploadBytes, &item.ReadingCount); err != nil {
			return nil, fmt.Errorf("scan usage history: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) DailyUsageHistory(ctx context.Context, source, timezone string, start, end time.Time) ([]DailyUsage, error) {
	query := `
		select bucket::date,download_bytes,upload_bytes,reading_count
		from (` + usageBucketsSQL("day", routerUsageFilter) + `) as daily
		order by 1`
	rows, err := s.db.Query(ctx, query, source, start, end, timezone)
	if err != nil {
		return nil, fmt.Errorf("query daily usage history: %w", err)
	}
	defer rows.Close()
	items := make([]DailyUsage, 0)
	for rows.Next() {
		var item DailyUsage
		if err := rows.Scan(&item.Date, &item.DownloadBytes, &item.UploadBytes, &item.ReadingCount); err != nil {
			return nil, fmt.Errorf("scan daily usage history: %w", err)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// SummarizeUsage totals connection usage in the window (start, end]. Intervals that
// straddle a window edge contribute the share of their bytes that falls inside it, with
// the same floor-based rounding as usageBucketsSQL; readings are counted by end time.
func (s *Store) SummarizeUsage(ctx context.Context, source string, start, end time.Time) (UsageSummary, error) {
	var us UsageSummary
	err := s.db.QueryRow(ctx, `
		select
			coalesce(sum(case
				when started_at>=$2 and ended_at<=$3 then download_bytes::numeric
				else floor(download_bytes::numeric*extract(epoch from hi-started_at)::numeric/seconds)
					- floor(download_bytes::numeric*extract(epoch from lo-started_at)::numeric/seconds)
			end),0)::bigint,
			coalesce(sum(case
				when started_at>=$2 and ended_at<=$3 then upload_bytes::numeric
				else floor(upload_bytes::numeric*extract(epoch from hi-started_at)::numeric/seconds)
					- floor(upload_bytes::numeric*extract(epoch from lo-started_at)::numeric/seconds)
			end),0)::bigint,
			count(*) filter (where ended_at<=$3)
		from (
			select
				started_at,
				ended_at,
				download_bytes,
				upload_bytes,
				greatest(started_at,$2) as lo,
				least(ended_at,$3) as hi,
				extract(epoch from ended_at-started_at)::numeric as seconds
			from usage_intervals
			where device_id is null
				and source=$1
				and ended_at>$2
				and started_at<$3
		) as clipped`,
		source,
		start,
		end).Scan(&us.DownloadBytes, &us.UploadBytes, &us.ReadingCount)
	if err != nil {
		return UsageSummary{}, fmt.Errorf("summarize usage: %w", err)
	}
	// Active devices: one index probe per non-archived device on
	// device_readings (device_id, recorded_at desc), as ListDevices does, instead of
	// scanning the whole history. Devices are not yet tagged with a source (BUG-13), so
	// this count cannot be scoped to the source above. A latest "online" row older than
	// activeDeviceStaleness polls is ignored, so a stopped worker does not leave devices
	// counted as active forever; with no interval configured, no recency bound applies.
	var onlineSince *time.Time
	if s.collectionInterval > 0 {
		cutoff := time.Now().Add(-activeDeviceStaleness * s.collectionInterval)
		onlineSince = &cutoff
	}
	err = s.db.QueryRow(ctx,
		`select
			count(*)
		from devices d
		cross join lateral (
			select
				online,
				recorded_at
			from device_readings
			where device_id=d.id
			order by recorded_at desc
			limit 1
		) latest
		where d.archived_at is null
			and latest.online
			and ($1::timestamptz is null or latest.recorded_at>=$1)
	`, onlineSince).Scan(&us.ActiveDevices)
	if err != nil {
		return UsageSummary{}, fmt.Errorf("count active devices: %w", err)
	}
	return us, nil
}

func (s *Store) LatestReadingTime(ctx context.Context, source string) (*time.Time, error) {
	var recordedAt *time.Time
	if err := s.db.QueryRow(ctx, `
		select
			max(recorded_at)
		from router_readings
		where
			collection_status='ok'
			and source=$1
		`, source).Scan(&recordedAt); err != nil {
		return nil, fmt.Errorf("latest reading: %w", err)
	}
	return recordedAt, nil
}
