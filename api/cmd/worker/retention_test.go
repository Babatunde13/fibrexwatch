package main

import (
	"testing"
	"time"
)

func TestRetentionCutoffs(t *testing.T) {
	now := time.Date(2026, time.March, 31, 12, 0, 0, 0, time.UTC)
	cutoffs := retentionCutoffs(now, 90, 365)
	if want := time.Date(2025, time.December, 31, 12, 0, 0, 0, time.UTC); !cutoffs.Raw.Equal(want) {
		t.Fatalf("raw cutoff = %s, want %s", cutoffs.Raw, want)
	}
	if want := time.Date(2025, time.March, 31, 12, 0, 0, 0, time.UTC); !cutoffs.Reports.Equal(want) {
		t.Fatalf("report cutoff = %s, want %s", cutoffs.Reports, want)
	}
	if !cutoffs.Raw.Before(now) || !cutoffs.Reports.Before(cutoffs.Raw) {
		t.Fatal("cutoffs must lie in the past, with reports kept longer than raw data")
	}
}
