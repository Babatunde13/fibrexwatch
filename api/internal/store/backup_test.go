package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBackupQueriesUseExplicitSafeAllowlist(t *testing.T) {
	want := []string{
		"routerReadings", "usageIntervals", "devices", "deviceAddresses",
		"deviceReadings", "collectorEvents", "dataPlanSettings",
		"reportScheduleSettings", "generatedReports",
		"networkQualityReadings",
	}
	queries := backupQueries("router-source")
	got := make([]string, 0, len(queries))
	for _, item := range queries {
		got = append(got, item.name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("backup tables = %v, want %v", got, want)
	}

	forbidden := []string{
		"users", "password", "credential", "session", "router_scan",
		"control_request", "worker_state",
	}
	for _, item := range queries {
		query := strings.ToLower(item.query)
		for _, secret := range forbidden {
			if strings.Contains(query, secret) {
				t.Errorf("backup query %q contains forbidden data source %q", item.name, secret)
			}
		}
	}
}

// fakeBackupRows serves pre-encoded json rows, standing in for pgx.Rows.
type fakeBackupRows struct {
	rows   []string
	index  int
	closed bool
	err    error
}

func (f *fakeBackupRows) Next() bool {
	if f.index >= len(f.rows) {
		return false
	}
	f.index++
	return true
}

func (f *fakeBackupRows) Scan(dest ...any) error {
	target, ok := dest[0].(*[]byte)
	if !ok {
		return fmt.Errorf("unexpected scan target %T", dest[0])
	}
	*target = []byte(f.rows[f.index-1])
	return nil
}

func (f *fakeBackupRows) Err() error { return f.err }

func (f *fakeBackupRows) Close() { f.closed = true }

// countingFlushWriter records how often the writer asked to flush.
type countingFlushWriter struct {
	bytes.Buffer
	flushes int
}

func (c *countingFlushWriter) Flush() error {
	c.flushes++
	return nil
}

func TestWriteBackupJSONStreamsValidDocument(t *testing.T) {
	large := make([]string, backupFlushRows*2+5)
	for index := range large {
		large[index] = fmt.Sprintf(`{"id":%d,"online":true}`, index+1)
	}
	sources := map[string]*fakeBackupRows{
		"devices":        {rows: []string{`{"id":1,"display_name":"Laptop"}`, `{"id":2,"display_name":null}`}},
		"deviceReadings": {rows: large},
		"empty":          {},
	}
	queries := []backupQuery{{name: "devices"}, {name: "deviceReadings"}, {name: "empty"}}
	open := func(item backupQuery) (backupRows, error) { return sources[item.name], nil }
	header := BackupHeader{
		SchemaVersion: 1,
		GeneratedAt:   time.Date(2026, time.November, 12, 9, 8, 7, 0, time.UTC),
		Source:        "test-source",
		Timezone:      "UTC",
	}

	var out countingFlushWriter
	if err := writeBackupJSON(&out, header, queries, open); err != nil {
		t.Fatal(err)
	}

	var document struct {
		BackupHeader
		Tables map[string][]map[string]any `json:"tables"`
	}
	if err := json.Unmarshal(out.Bytes(), &document); err != nil {
		t.Fatalf("export is not valid JSON: %v\n%s", err, out.String())
	}
	if document.SchemaVersion != 1 || document.Source != "test-source" ||
		!document.GeneratedAt.Equal(header.GeneratedAt) {
		t.Fatalf("unexpected header: %+v", document.BackupHeader)
	}
	if got := len(document.Tables["devices"]); got != 2 {
		t.Fatalf("devices rows = %d, want 2", got)
	}
	if got := len(document.Tables["deviceReadings"]); got != len(large) {
		t.Fatalf("deviceReadings rows = %d, want %d", got, len(large))
	}
	if rows, ok := document.Tables["empty"]; !ok || len(rows) != 0 {
		t.Fatalf("empty table = %v (present %v), want []", rows, ok)
	}
	// Two periodic flushes for the large table, one per table, one at the end.
	if out.flushes < 2+len(queries)+1 {
		t.Fatalf("flushes = %d, want periodic flushing", out.flushes)
	}
	for name, source := range sources {
		if !source.closed {
			t.Errorf("rows for %s were not closed", name)
		}
	}
}

func TestWriteBackupJSONReturnsRowErrors(t *testing.T) {
	failing := &fakeBackupRows{rows: []string{`{"id":1}`}, err: errors.New("connection lost")}
	open := func(backupQuery) (backupRows, error) { return failing, nil }
	err := writeBackupJSON(io.Discard, BackupHeader{}, []backupQuery{{name: "devices"}}, open)
	if err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("error = %v, want row iteration error", err)
	}
	if !failing.closed {
		t.Fatal("rows were not closed after an error")
	}
}

func TestWriteBackupJSONReturnsQueryErrors(t *testing.T) {
	open := func(backupQuery) (backupRows, error) { return nil, errors.New("permission denied") }
	err := writeBackupJSON(io.Discard, BackupHeader{}, []backupQuery{{name: "devices"}}, open)
	if err == nil || !strings.Contains(err.Error(), "export backup devices") {
		t.Fatalf("error = %v, want query error naming the table", err)
	}
}
