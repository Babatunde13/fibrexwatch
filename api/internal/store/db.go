package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store owns the PostgreSQL pool and exposes domain persistence operations.
type Store struct {
	db *pgxpool.Pool
	// collectionInterval is the configured polling interval; see SetCollectionInterval.
	collectionInterval time.Duration
}

func Open(ctx context.Context, databaseURL string) (*Store, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	// The usage bucket queries expand intervals with a lateral generate_series whose row
	// estimate is far too high, which pushes month-long windows over jit_above_cost and
	// adds ~200ms of JIT compilation to a ~20ms query. These are short OLTP queries, so
	// JIT is disabled unless the URL sets it explicitly.
	if _, ok := config.ConnConfig.RuntimeParams["jit"]; !ok {
		config.ConnConfig.RuntimeParams["jit"] = "off"
	}
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := db.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() {
	s.db.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	return s.db.Ping(ctx)
}

func (s *Store) Acquire(ctx context.Context) (*pgxpool.Conn, error) {
	return s.db.Acquire(ctx)
}

func isNoRows(err error) bool {
	return err == pgx.ErrNoRows
}
