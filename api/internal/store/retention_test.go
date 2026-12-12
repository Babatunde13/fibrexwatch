package store

import "testing"

func TestPruneResultTotal(t *testing.T) {
	result := PruneResult{
		DeviceReadings: 1, RouterReadings: 2, NetworkQualityReadings: 3, CollectorEvents: 4,
		CollectionRequests: 5, RouterScanRequests: 6, GeneratedReports: 7,
		AlertAcknowledgements: 8, Alerts: 9,
	}
	if got := result.Total(); got != 45 {
		t.Fatalf("Total() = %d, want 45", got)
	}
	if got := (PruneResult{}).Total(); got != 0 {
		t.Fatalf("empty Total() = %d, want 0", got)
	}
}
