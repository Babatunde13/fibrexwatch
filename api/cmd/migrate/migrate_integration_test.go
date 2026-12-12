package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/local/mtn-fibrex/api/migrations"
)

// The integration tests create and drop their own database, so they never touch application
// data. Set MIGRATE_TEST_ADMIN_URL to a role that may CREATE DATABASE, for example
// postgres://user:pass@localhost:5433/postgres?sslmode=disable.
const testDatabaseName = "fibrex_goose_test"

func TestMigrateFreshDatabase(t *testing.T) {
	ctx := context.Background()
	databaseURL := createTestDatabase(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := run(ctx, databaseURL, migrations.FS, logger); err != nil {
		t.Fatalf("first run: %v", err)
	}
	db := openTestDB(t, databaseURL)
	latest := latestMigrationVersion(t)
	assertAppliedVersions(t, db, latest)

	// Re-running must be a no-op.
	if err := run(ctx, databaseURL, migrations.FS, logger); err != nil {
		t.Fatalf("second run: %v", err)
	}
	assertAppliedVersions(t, db, latest)
}

func TestMigrateBaselinesLegacyDatabase(t *testing.T) {
	ctx := context.Background()
	databaseURL := createTestDatabase(t)
	db := openTestDB(t, databaseURL)
	replayLegacyMigrations(t, db, legacyBaselineVersion)

	// 00002 rewrites source 'legacy' to 'simulated'. A row written after it ran must survive.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO router_readings (recorded_at, collection_status, source)
		VALUES ('2020-01-01T00:00:00Z', 'ok', 'legacy')`); err != nil {
		t.Fatalf("insert sentinel: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := run(ctx, databaseURL, migrations.FS, logger); err != nil {
		t.Fatalf("first run: %v", err)
	}
	latest := latestMigrationVersion(t)
	assertAppliedVersions(t, db, latest)
	assertSentinelUntouched(t, db)

	// 00018 is newer than the baseline, so it must have run.
	var hasIndex bool
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('collection_requests_pending_source_idx') IS NOT NULL",
	).Scan(&hasIndex); err != nil {
		t.Fatalf("check 00018 index: %v", err)
	}
	if !hasIndex {
		t.Fatal("migration 00018 did not run after the baseline")
	}

	if err := run(ctx, databaseURL, migrations.FS, logger); err != nil {
		t.Fatalf("second run: %v", err)
	}
	assertAppliedVersions(t, db, latest)
	assertSentinelUntouched(t, db)
}

func TestMigrateRefusesPartialLegacyDatabase(t *testing.T) {
	ctx := context.Background()
	databaseURL := createTestDatabase(t)
	db := openTestDB(t, databaseURL)
	replayLegacyMigrations(t, db, 5)

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := run(ctx, databaseURL, migrations.FS, logger)
	if !errors.Is(err, errPartialLegacySchema) {
		t.Fatalf("run() error = %v, want errPartialLegacySchema", err)
	}
	var hasVersionTable bool
	if err := db.QueryRowContext(ctx,
		"SELECT to_regclass('goose_db_version') IS NOT NULL",
	).Scan(&hasVersionTable); err != nil {
		t.Fatalf("check version table: %v", err)
	}
	if hasVersionTable {
		t.Fatal("a refused baseline must not leave a goose version table behind")
	}
}

// TestMaintenanceWindowActive covers the rule that tags collector events as suppressed. It runs
// inside every event insert, so bad rows must make a window inactive instead of failing.
func TestMaintenanceWindowActive(t *testing.T) {
	ctx := context.Background()
	databaseURL := createTestDatabase(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := run(ctx, databaseURL, migrations.FS, logger); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	db := openTestDB(t, databaseURL)

	const oneOff = `'one-off','2026-11-21T10:00:00Z','2026-11-21T11:00:00Z','{}',NULL,NULL,'UTC'`
	// Saturday 23:30 for 90 minutes.
	const overnight = `'weekly',NULL,NULL,'{6}',1410,90,'Africa/Lagos'`
	// Sunday 10:00 for 60 minutes; London clocks go forward on Sunday 2026-03-29.
	const london = `'weekly',NULL,NULL,'{0}',600,60,'Europe/London'`
	tests := []struct {
		name, window, at string
		want             bool
	}{
		{"one-off at the start", oneOff, "2026-11-21T10:00:00Z", true},
		{"one-off at the end", oneOff, "2026-11-21T11:00:00Z", false},
		{"weekly before midnight", overnight, "2026-11-21T23:45:00+01:00", true},
		{"weekly past midnight", overnight, "2026-11-22T00:15:00+01:00", true},
		{"weekly after its duration", overnight, "2026-11-22T01:00:00+01:00", false},
		{"weekly on another day", overnight, "2026-11-20T23:45:00+01:00", false},
		{"weekly on a DST change day", london, "2026-03-29T10:00:00+01:00", true},
		{"weekly before its start on a DST change day", london, "2026-03-29T09:59:00+01:00", false},
		{"unknown time zone", `'weekly',NULL,NULL,'{0,1,2,3,4,5,6}',0,1440,'Not/AZone'`, "2026-11-21T10:00:00Z", false},
		{"null weekday", `'weekly',NULL,NULL,ARRAY[NULL]::smallint[],0,1440,'UTC'`, "2026-11-21T10:00:00Z", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := db.ExecContext(ctx, "DELETE FROM maintenance_windows"); err != nil {
				t.Fatalf("clear windows: %v", err)
			}
			// The window text is a constant above, never external input.
			if _, err := db.ExecContext(ctx, `
				INSERT INTO maintenance_windows (source,label,created_by,kind,starts_at,ends_at,
					weekdays,start_minute,duration_minutes,timezone)
				VALUES ('simulated','test','test',`+tt.window+`)`); err != nil {
				t.Fatalf("insert window: %v", err)
			}
			var got bool
			if err := db.QueryRowContext(ctx,
				"SELECT active_maintenance_window_id(NULL,$1::text::timestamptz) IS NOT NULL", tt.at,
			).Scan(&got); err != nil {
				t.Fatalf("active window: %v", err)
			}
			if got != tt.want {
				t.Fatalf("active at %s = %v, want %v", tt.at, got, tt.want)
			}
		})
	}
}

// createTestDatabase recreates the throwaway database and drops it when the test ends.
func createTestDatabase(t *testing.T) string {
	t.Helper()
	adminURL := os.Getenv("MIGRATE_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Skip("MIGRATE_TEST_ADMIN_URL is not set")
	}
	admin, err := sql.Open("pgx", adminURL)
	if err != nil {
		t.Fatalf("open admin database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	ctx := context.Background()
	drop := "DROP DATABASE IF EXISTS " + testDatabaseName + " WITH (FORCE)"
	if _, err := admin.ExecContext(ctx, drop); err != nil {
		t.Fatalf("drop stale test database: %v", err)
	}
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+testDatabaseName); err != nil {
		t.Fatalf("create test database: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), drop); err != nil {
			t.Errorf("drop test database: %v", err)
		}
	})

	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parse MIGRATE_TEST_ADMIN_URL: %v", err)
	}
	parsed.Path = "/" + testDatabaseName
	return parsed.String()
}

func openTestDB(t *testing.T, databaseURL string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	// Close before the database is dropped; cleanups run in reverse order.
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// replayLegacyMigrations reproduces the old compose step: psql runs each file whole, in order.
func replayLegacyMigrations(t *testing.T, db *sql.DB, through int64) {
	t.Helper()
	for _, name := range migrationFiles(t) {
		if migrationVersion(t, name) > through {
			break
		}
		body, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		// Without arguments pgx uses the simple protocol, which accepts multiple statements.
		if _, err := db.ExecContext(context.Background(), string(body)); err != nil {
			t.Fatalf("replay %s: %v", name, err)
		}
	}
}

func assertAppliedVersions(t *testing.T, db *sql.DB, latest int64) {
	t.Helper()
	rows, err := db.QueryContext(context.Background(),
		"SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY id")
	if err != nil {
		t.Fatalf("list applied versions: %v", err)
	}
	defer rows.Close()
	var got []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		got = append(got, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read versions: %v", err)
	}
	// Each version, including goose's seed version 0, is recorded exactly once.
	want := make([]int64, 0, latest+1)
	for v := int64(0); v <= latest; v++ {
		want = append(want, v)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("applied versions = %v, want %v", got, want)
	}
}

func assertSentinelUntouched(t *testing.T, db *sql.DB) {
	t.Helper()
	var source string
	if err := db.QueryRowContext(context.Background(),
		"SELECT source FROM router_readings WHERE recorded_at = '2020-01-01T00:00:00Z'",
	).Scan(&source); err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if source != "legacy" {
		t.Fatalf("sentinel source = %q; a pre-goose migration was replayed", source)
	}
}

func migrationFiles(t *testing.T) []string {
	t.Helper()
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}
	sort.Strings(names)
	return names
}

func latestMigrationVersion(t *testing.T) int64 {
	t.Helper()
	names := migrationFiles(t)
	return migrationVersion(t, names[len(names)-1])
}

func migrationVersion(t *testing.T, name string) int64 {
	t.Helper()
	prefix, _, _ := strings.Cut(name, "_")
	v, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil {
		t.Fatalf("migration %s has no numeric version: %v", name, err)
	}
	return v
}
