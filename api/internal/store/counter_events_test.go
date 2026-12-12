package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCounterResetEventDetail(t *testing.T) {
	previous := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	current := time.Date(2026, 3, 1, 11, 0, 0, 500, time.FixedZone("WAT", 3600))

	raw, err := counterResetEventDetail("router-a \"quoted\"", previous, current)
	if err != nil {
		t.Fatalf("counterResetEventDetail returned error: %v", err)
	}

	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("detail is not valid JSON: %v (%s)", err, raw)
	}
	want := map[string]string{
		"message":            counterResetMessage,
		"recordedAt":         "2026-03-01T10:00:00.0000005Z",
		"previousRecordedAt": "2026-03-01T10:00:00Z",
		"source":             "router-a \"quoted\"",
	}
	if len(got) != len(want) {
		t.Fatalf("detail has %d fields, want %d: %v", len(got), len(want), got)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("detail[%q] = %q, want %q", key, got[key], value)
		}
	}
	if got["message"] == "" {
		t.Error("detail message must not be empty")
	}
}
