package store

import (
	"strings"
	"testing"
	"time"
)

func TestEstimatedGapThreshold(t *testing.T) {
	cases := []struct {
		interval time.Duration
		want     time.Duration
	}{
		{0, 2 * time.Minute},
		{-time.Second, 2 * time.Minute},
		{time.Minute, 150 * time.Second},
		{2 * time.Minute, 5 * time.Minute},
		{5 * time.Second, 12500 * time.Millisecond},
	}
	for _, tc := range cases {
		if got := estimatedGapThreshold(tc.interval); got != tc.want {
			t.Errorf("estimatedGapThreshold(%v) = %v, want %v", tc.interval, got, tc.want)
		}
	}
}

func TestIsEstimatedInterval(t *testing.T) {
	cases := []struct {
		name     string
		elapsed  time.Duration
		interval time.Duration
		want     bool
	}{
		{"one poll at 2m interval", 2*time.Minute + 3*time.Second, 2 * time.Minute, false},
		{"two polls at 2m interval", 4 * time.Minute, 2 * time.Minute, false},
		{"three polls at 2m interval", 6 * time.Minute, 2 * time.Minute, true},
		{"exactly at threshold", 150 * time.Second, time.Minute, false},
		{"just over threshold", 151 * time.Second, time.Minute, true},
		{"unset interval keeps legacy", 3 * time.Minute, 0, true},
	}
	for _, tc := range cases {
		if got := isEstimatedInterval(tc.elapsed, tc.interval); got != tc.want {
			t.Errorf("%s: isEstimatedInterval(%v, %v) = %v, want %v",
				tc.name, tc.elapsed, tc.interval, got, tc.want)
		}
	}
}

func TestUsageBucketsSQLUsesUnitAndFilter(t *testing.T) {
	query := usageBucketsSQL("hour", "device_id=$1")
	for _, want := range []string{
		"date_trunc('hour',started_at at time zone $4)",
		"interval '1 hour'",
		"where device_id=$1",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query is missing %q", want)
		}
	}
}
