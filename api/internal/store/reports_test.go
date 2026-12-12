package store

import (
	"testing"
	"time"
)

func TestReportPeriod(t *testing.T) {
	lagos := time.FixedZone("WAT", 3600)
	day := func(month time.Month, d int) time.Time {
		return time.Date(2026, month, d, 0, 0, 0, 0, lagos)
	}
	weekly := ReportSchedule{Frequency: "weekly", Weekday: 1}
	monthly := ReportSchedule{Frequency: "monthly", MonthDay: 5}
	tests := []struct {
		name           string
		schedule       ReportSchedule
		now            time.Time
		start, closeAt time.Time
	}{
		// 2026-06-08 is a Monday.
		{"weekly at the close", weekly, day(time.June, 8), day(time.June, 1), day(time.June, 8)},
		{"weekly just before the close", weekly, day(time.June, 8).Add(-time.Second), day(time.May, 25), day(time.June, 1)},
		{"weekly later in the week", weekly, day(time.June, 14).Add(23 * time.Hour), day(time.June, 1), day(time.June, 8)},
		{"monthly at the close", monthly, day(time.June, 5), day(time.May, 5), day(time.June, 5)},
		{"monthly just before the close", monthly, day(time.June, 5).Add(-time.Second), day(time.April, 5), day(time.May, 5)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, closeAt := reportPeriod(tt.schedule, tt.now)
			if !start.Equal(tt.start) || !closeAt.Equal(tt.closeAt) {
				t.Fatalf("reportPeriod() = %s to %s, want %s to %s", start, closeAt, tt.start, tt.closeAt)
			}
		})
	}
}

func TestReportDue(t *testing.T) {
	closeAt := time.Date(2026, time.June, 8, 0, 0, 0, 0, time.UTC)
	at := func(offset time.Duration) *time.Time {
		value := closeAt.Add(offset)
		return &value
	}
	tests := []struct {
		name                        string
		generatedAt, closeReadingAt *time.Time
		now                         time.Time
		want                        bool
	}{
		{"no reading since the close", nil, nil, *at(time.Hour), false},
		{"early report but still no closing reading", at(time.Minute), nil, *at(time.Hour), false},
		{"first report", nil, at(time.Minute), *at(2 * time.Minute), true},
		{"first report after a long outage", nil, at(72 * time.Hour), *at(73 * time.Hour), true},
		{"complete report", at(2 * time.Minute), at(time.Minute), *at(time.Hour), false},
		{"generated at the closing reading", at(time.Minute), at(time.Minute), *at(time.Hour), false},
		{"early report within grace", at(time.Minute), at(3 * time.Hour), *at(4 * time.Hour), true},
		{"early report at the end of grace", at(time.Minute), at(3 * time.Hour), *at(reportRefreshGrace), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := reportDue(tt.generatedAt, tt.closeReadingAt, closeAt, tt.now); got != tt.want {
				t.Fatalf("reportDue() = %v, want %v", got, tt.want)
			}
		})
	}
}
