package router

import (
	"testing"
	"time"
)

func TestCalculateDelta(t *testing.T) {
	base := time.Date(2026, 1, 1, 17, 14, 28, 0, time.UTC)
	at := func(d time.Duration) time.Time { return base.Add(d) }

	tests := []struct {
		name              string
		previous          TrafficCounters
		current           TrafficCounters
		maxBytesPerSecond uint64
		want              Delta
	}{
		{
			name: "normal interval",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 100, UploadBytes: 50, UptimeSeconds: 60,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 175, UploadBytes: 65,
				UptimeSeconds: 120,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 75, UploadBytes: 15},
		},
		{
			name: "real reboot (uptime decreased)",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 1000, UploadBytes: 500, UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 25, UploadBytes: 10,
				UptimeSeconds: 20,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 25, UploadBytes: 10, Reset: true},
		},
		{
			name: "duplicate counters",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 1000, UploadBytes: 500, UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 1000, UploadBytes: 500,
				UptimeSeconds: 3660,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{},
		},
		{
			name: "long collection gap",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 1000, UploadBytes: 500, UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Hour), DownloadBytes: 1600, UploadBytes: 800,
				UptimeSeconds: 7200,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 600, UploadBytes: 300},
		},
		{
			// Real reading from the HG8145X7-10 (usage interval #266, BUG-01).
			name: "32-bit download wrap from real data",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 4_185_479_634, UploadBytes: 403_679_157,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 4_854_409,
				UploadBytes: 567_449_595,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want: Delta{
				DownloadBytes: 114_342_071, UploadBytes: 163_770_438, Wrapped: true,
			},
		},
		{
			name: "upload-only wrap",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 1_000_000, UploadBytes: 4_000_000_000,
				UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 3_000_000, UploadBytes: 100_000,
				UptimeSeconds: 3660,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want: Delta{
				DownloadBytes: 2_000_000, UploadBytes: 295_067_296, Wrapped: true,
			},
		},
		{
			name: "both directions wrap",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 4_200_000_000, UploadBytes: 4_290_000_000,
				UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 50_000_000,
				UploadBytes: 1_000_000, UptimeSeconds: 3660,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want: Delta{
				DownloadBytes: 144_967_296, UploadBytes: 5_967_296, Wrapped: true,
			},
		},
		{
			name: "wrap with unknown uptime",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 4_294_000_000, UploadBytes: 500,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 32_704, UploadBytes: 700,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 1_000_000, UploadBytes: 200, Wrapped: true},
		},
		{
			// A wrap would mean 1,594,972,296 B in 10 s, above the 1.5 GB cap.
			name: "implausible wrap is a reset for that direction",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 2_700_000_000, UploadBytes: 500,
				UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(10 * time.Second), DownloadBytes: 5_000, UploadBytes: 800,
				UptimeSeconds: 3610,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 5_000, UploadBytes: 300, Reset: true},
		},
		{
			name: "cap disabled computes implausible wrap",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 2_700_000_000, UploadBytes: 500,
				UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(10 * time.Second), DownloadBytes: 5_000, UploadBytes: 800,
				UptimeSeconds: 3610,
			},
			maxBytesPerSecond: 0,
			want: Delta{
				DownloadBytes: 1_594_972_296, UploadBytes: 300, Wrapped: true,
			},
		},
		{
			// With unknown uptime a reboot looks like a decrease. Booking it as a
			// wrap would add 2,794,977,296 B, which is at least half the 32-bit
			// range, so it is a reset even though the rate cap (9 GB) allows it.
			name: "decrease from low counter with unknown uptime is a reset",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 1_500_000_000, UploadBytes: 403_679_157,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 10_000, UploadBytes: 20_000,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 10_000, UploadBytes: 20_000, Reset: true},
		},
		{
			// 2^32 - 2,147,483,649 + 0 = 2,147,483,647, just below 2^31.
			name: "wrap just below half the counter range",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 2_147_483_649, UploadBytes: 500,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 0, UploadBytes: 500,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 2_147_483_647, Wrapped: true},
		},
		{
			// 2^32 - 2,147,483,648 + 0 = 2^31 exactly.
			name: "wrap of half the counter range is a reset",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 2_147_483_648, UploadBytes: 500,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 0, UploadBytes: 500,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{Reset: true},
		},
		{
			name: "64-bit counter decrease is a reset for that direction only",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 5_000_000_000, UploadBytes: 500,
				UptimeSeconds: 3600,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 1_000, UploadBytes: 800,
				UptimeSeconds: 3660,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want:              Delta{DownloadBytes: 1_000, UploadBytes: 300, Reset: true},
		},
		{
			name: "reboot overrides wrap logic",
			previous: TrafficCounters{
				RecordedAt: at(0), DownloadBytes: 4_185_479_634, UploadBytes: 403_679_157,
				UptimeSeconds: 86_400,
			},
			current: TrafficCounters{
				RecordedAt: at(time.Minute), DownloadBytes: 4_854_409,
				UploadBytes: 567_449_595, UptimeSeconds: 45,
			},
			maxBytesPerSecond: DefaultMaxBytesPerSecond,
			want: Delta{
				DownloadBytes: 4_854_409, UploadBytes: 567_449_595, Reset: true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalculateDelta(tt.previous, tt.current, tt.maxBytesPerSecond)
			if got != tt.want {
				t.Fatalf("CalculateDelta() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
