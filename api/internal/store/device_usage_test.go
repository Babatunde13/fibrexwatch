package store

import (
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
)

func TestDeviceCounterUsage(t *testing.T) {
	const wrap = uint64(1) << 32
	start := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name                             string
		previousDownload, previousUpload uint64
		currentDownload, currentUpload   uint64
		elapsed                          time.Duration
		wantDownload, wantUpload         uint64
		wantEstimated                    bool
	}{
		{"normal growth", 1000, 500, 1750, 620, time.Minute, 750, 120, false},
		{"one direction wraps", wrap - 100, 500, 50, 620, time.Minute, 150, 120, false},
		{"both directions reset", 1000, 500, 125, 40, time.Minute, 125, 40, true},
		{"one direction resets", 1000, 500, 1100, 25, time.Minute, 100, 25, true},
		{"64-bit counter resets", wrap + 1000, 500, 125, 620, time.Minute, 125, 120, true},
		{"gap at the threshold", 1000, 500, 1750, 620, 150 * time.Second, 750, 120, false},
		{"gap above the threshold", 1000, 500, 1750, 620, 151 * time.Second, 750, 120, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			previous := router.TrafficCounters{
				RecordedAt: start, DownloadBytes: test.previousDownload, UploadBytes: test.previousUpload,
			}
			current := router.TrafficCounters{
				RecordedAt:    start.Add(test.elapsed),
				DownloadBytes: test.currentDownload,
				UploadBytes:   test.currentUpload,
			}
			delta, estimated := deviceCounterUsage(previous, current, time.Minute)
			if delta.DownloadBytes != test.wantDownload || delta.UploadBytes != test.wantUpload {
				t.Fatalf("usage = (%d, %d), want (%d, %d)",
					delta.DownloadBytes, delta.UploadBytes, test.wantDownload, test.wantUpload)
			}
			if estimated != test.wantEstimated {
				t.Fatalf("estimated = %t, want %t", estimated, test.wantEstimated)
			}
		})
	}
}
