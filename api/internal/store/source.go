package store

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// DefaultSourceCacheTTL is how long a resolved data source is reused before the
// database is asked again.
const DefaultSourceCacheTTL = 30 * time.Second

// LatestDataSource returns the source the ingestion worker is actually writing: the
// source of the most recent successful router reading or, before any reading exists,
// of the most recently heard-from worker. It returns "" when neither exists.
func (s *Store) LatestDataSource(ctx context.Context) (string, error) {
	var source string
	if err := s.db.QueryRow(ctx, `
		select coalesce(
			(
				select source
				from router_readings
				where collection_status='ok'
				order by recorded_at desc
				limit 1
			),
			(
				select source
				from worker_status
				order by heartbeat_at desc
				limit 1
			),
			''
		)`).Scan(&source); err != nil {
		return "", fmt.Errorf("latest data source: %w", err)
	}
	return source, nil
}

// SourceResolver resolves the data source the API should read, caching the answer
// briefly. The API's own ROUTER_ADAPTER may differ from the worker's, so the source is
// taken from the data the worker wrote and the configured value is only a fallback.
type SourceResolver struct {
	lookup   func(context.Context) (string, error)
	fallback string
	ttl      time.Duration
	now      func() time.Time

	mu        sync.Mutex
	source    string
	expiresAt time.Time
}

// NewSourceResolver returns a resolver that reads the active source from repository and
// falls back to fallback (normally the configured ROUTER_ADAPTER) when no data exists.
func NewSourceResolver(repository *Store, fallback string, ttl time.Duration) *SourceResolver {
	return newSourceResolver(repository.LatestDataSource, fallback, ttl, time.Now)
}

func newSourceResolver(
	lookup func(context.Context) (string, error),
	fallback string,
	ttl time.Duration,
	now func() time.Time,
) *SourceResolver {
	return &SourceResolver{lookup: lookup, fallback: fallback, ttl: ttl, now: now}
}

// Source returns the active data source. It always returns a usable value: on a lookup
// error it returns the last resolved source (or the fallback) together with the error,
// and it retries the lookup on the next call.
func (r *SourceResolver) Source(ctx context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.source != "" && now.Before(r.expiresAt) {
		return r.source, nil
	}
	source, err := r.lookup(ctx)
	if err != nil {
		if r.source != "" {
			return r.source, err
		}
		return r.fallback, err
	}
	if source == "" {
		source = r.fallback
	}
	r.source = source
	r.expiresAt = now.Add(r.ttl)
	return source, nil
}
