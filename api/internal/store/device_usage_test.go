package store

import "testing"

func TestDeviceCounterDelta(t *testing.T) {
	tests := []struct {
		name                             string
		previousDownload, previousUpload uint64
		currentDownload, currentUpload   uint64
		wantDownload, wantUpload         uint64
	}{
		{"normal growth", 1000, 500, 1750, 620, 750, 120},
		{"counter reset", 1000, 500, 125, 40, 125, 40},
		{"one direction reset", 1000, 500, 1100, 25, 100, 25},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			download, upload := deviceCounterDelta(test.previousDownload, test.previousUpload, test.currentDownload, test.currentUpload)
			if download != test.wantDownload || upload != test.wantUpload {
				t.Fatalf("delta = (%d, %d), want (%d, %d)", download, upload, test.wantDownload, test.wantUpload)
			}
		})
	}
}
