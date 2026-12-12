package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/pressly/goose/v3/database"
)

// Before goose, docker compose replayed every SQL file with psql on each start and recorded
// nothing. Databases created that way already contain migrations 1..legacyBaselineVersion but
// have no goose version table, so a plain `goose up` would replay all of them (00002 rewrites
// data). The baseline records those versions as applied without running them.
//
// legacyBaselineVersion is the last migration that existed before goose was adopted. It must
// never change: later migrations are applied normally by goose.
const legacyBaselineVersion int64 = 17

const (
	// legacySchemaTable exists once 00001 has run, so its presence means "not a fresh database".
	legacySchemaTable = "router_readings"
	// legacyLatestTable is created by 00017, the last pre-goose migration.
	legacyLatestTable = "notification_preferences"
	// baselineLockID serialises concurrent migrate runs while the baseline is decided. It differs
	// from goose's own advisory lock ID, which is taken later on a separate connection.
	baselineLockID int64 = 0x46696272654d6967
)

// errPartialLegacySchema reports a pre-goose database that stops short of the baseline version.
var errPartialLegacySchema = errors.New("partial pre-goose schema")

// schemaState describes what the migrate command found in the target database.
type schemaState struct {
	// HasVersionTable is true when the goose version table already exists.
	HasVersionTable bool
	// HasLegacySchema is true when the schema from 00001 exists.
	HasLegacySchema bool
	// HasLatestLegacy is true when the schema from the last pre-goose migration exists.
	HasLatestLegacy bool
}

// decideBaseline returns the version up to which migrations must be recorded as applied without
// running them. Zero means no baseline is needed.
//
// Rules:
//   - goose table present: goose already tracks the database, no baseline.
//   - no goose table and no schema: fresh database, goose runs every migration.
//   - no goose table, full pre-goose schema: record 1..legacyBaselineVersion as applied.
//   - no goose table, partial pre-goose schema: refuse, because guessing the applied set could
//     skip a migration or replay a data-changing one.
//
// Returns:
//
//	The baseline version, or an error wrapping errPartialLegacySchema.
func decideBaseline(state schemaState) (int64, error) {
	if state.HasVersionTable || !state.HasLegacySchema {
		return 0, nil
	}
	if !state.HasLatestLegacy {
		return 0, fmt.Errorf(
			"%w: table %s exists but %s does not, and there is no goose version table; "+
				"apply the pre-goose migrations up to %05d with psql first, then rerun migrate",
			errPartialLegacySchema, legacySchemaTable, legacyLatestTable, legacyBaselineVersion,
		)
	}
	return legacyBaselineVersion, nil
}

// baselineLegacyDatabase records the pre-goose migrations as applied on a database that the old
// psql replay created. It runs in one transaction under an advisory lock, so a crash leaves
// either no version table or a complete baseline, and concurrent runs baseline at most once.
//
// Returns:
//
//	The baseline version that was recorded, or 0 when none was needed.
func baselineLegacyDatabase(
	ctx context.Context,
	db *sql.DB,
	store database.Store,
	logger *slog.Logger,
) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin baseline transaction: %w", err)
	}
	// Releases the advisory lock when no baseline is written; a no-op after Commit.
	defer func() { _ = tx.Rollback() }()

	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", baselineLockID); err != nil {
		return 0, fmt.Errorf("lock baseline: %w", err)
	}
	state, err := readSchemaState(ctx, tx, store)
	if err != nil {
		return 0, err
	}
	version, err := decideBaseline(state)
	if err != nil || version == 0 {
		return 0, err
	}

	logger.Warn(
		"BASELINE: pre-goose database detected; recording migrations as applied WITHOUT running them",
		"table", store.Tablename(), "from", 1, "to", version,
	)
	if err = store.CreateVersionTable(ctx, tx); err != nil {
		return 0, fmt.Errorf("create %s: %w", store.Tablename(), err)
	}
	// goose seeds a new version table with version 0; keep the same shape.
	for v := int64(0); v <= version; v++ {
		if err = store.Insert(ctx, tx, database.InsertRequest{Version: v}); err != nil {
			return 0, fmt.Errorf("record baseline version %d: %w", v, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit baseline: %w", err)
	}
	logger.Warn("BASELINE: recorded pre-goose migrations as applied", "through", version)
	return version, nil
}

// readSchemaState inspects the database inside the baseline transaction.
func readSchemaState(ctx context.Context, tx *sql.Tx, store database.Store) (schemaState, error) {
	var state schemaState
	extended, ok := store.(database.StoreExtender)
	if !ok {
		return state, errors.New("goose store cannot check whether its version table exists")
	}
	exists, err := extended.TableExists(ctx, tx)
	if err != nil {
		return state, fmt.Errorf("check %s: %w", store.Tablename(), err)
	}
	state.HasVersionTable = exists
	if state.HasLegacySchema, err = tableExists(ctx, tx, legacySchemaTable); err != nil {
		return state, err
	}
	if state.HasLatestLegacy, err = tableExists(ctx, tx, legacyLatestTable); err != nil {
		return state, err
	}
	return state, nil
}

// tableExists reports whether name resolves to a table on the current search_path.
func tableExists(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists); err != nil {
		return false, fmt.Errorf("check table %s: %w", name, err)
	}
	return exists, nil
}
