package alerts

import (
	"strings"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
	"github.com/local/mtn-fibrex/api/internal/store"
)

var testNow = time.Date(2026, time.March, 20, 12, 0, 0, 0, time.UTC)

// healthySnapshot raises no alerts.
func healthySnapshot() Snapshot {
	latest := testNow.Add(-30 * time.Second)
	return Snapshot{
		Now: testNow, Source: "test", CollectionInterval: time.Minute, QualityInterval: 5 * time.Minute,
		Worker: &store.WorkerStatus{}, LatestReadingAt: &latest, Network: qualityReadings(5, nil),
	}
}

// qualityReadings returns count readings ending now; change edits the last three.
func qualityReadings(count int, change func(*networkquality.Reading)) []networkquality.Reading {
	readings := make([]networkquality.Reading, count)
	for i := range readings {
		readings[i] = networkquality.Reading{
			RecordedAt:       testNow.Add(time.Duration(i-count+1) * 5 * time.Minute),
			GatewayReachable: true, InternetReachable: true, DNSReachable: true,
		}
		if change != nil && i >= count-networkquality.RaiseAfter {
			change(&readings[i])
		}
	}
	return readings
}

func TestEvaluateRules(t *testing.T) {
	windowID := int64(4)
	latency := 350
	tests := map[string]struct {
		change   func(*Snapshot)
		kind     string
		severity string
		key      string
		message  string
	}{
		"healthy":        {change: func(*Snapshot) {}},
		"no reading yet": {change: func(s *Snapshot) { s.LatestReadingAt = nil }},
		"collector failing": {
			func(s *Snapshot) {
				s.Worker = &store.WorkerStatus{ConsecutiveFailures: 1, LastError: "router timeout"}
			}, KindCollectorFailed, "critical", "test:collector", "router timeout",
		},
		"waiting for the router before any reading": {
			func(s *Snapshot) {
				s.LatestReadingAt = nil
				s.Worker = &store.WorkerStatus{LastError: "Waiting for router"}
			}, KindCollectorFailed, "critical", "test:collector", "Waiting for router",
		},
		"collector stale": {
			func(s *Snapshot) { old := testNow.Add(-3 * time.Minute); s.LatestReadingAt = &old },
			KindCollectorFailed, "critical", "test:collector", "20 Mar 2026 11:57 UTC",
		},
		"plan not configured": {change: func(s *Snapshot) { s.Plan = PlanUsage{UsedBytes: 10, ProjectedBytes: 20, Thresholds: []int32{50}} }},
		"plan below every threshold": {change: func(s *Snapshot) {
			s.Plan = PlanUsage{AllowanceBytes: 100, UsedBytes: 49, Thresholds: []int32{50, 75}}
		}},
		"plan highest threshold wins": {
			func(s *Snapshot) {
				s.Plan = PlanUsage{CycleStart: "2026-03-01", AllowanceBytes: 100, UsedBytes: 80, Thresholds: []int32{90, 50, 75}}
			}, KindPlanThreshold, "warning", "test:plan-threshold:2026-03-01:75", "80.0%",
		},
		"plan 90 percent is critical": {
			func(s *Snapshot) {
				s.Plan = PlanUsage{CycleStart: "2026-03-01", AllowanceBytes: 100, UsedBytes: 90, Thresholds: []int32{50, 90}}
			}, KindPlanThreshold, "critical", "test:plan-threshold:2026-03-01:90", "90.0%",
		},
		"plan projection": {
			func(s *Snapshot) {
				s.Plan = PlanUsage{CycleStart: "2026-03-01", AllowanceBytes: 100, UsedBytes: 10, ProjectedBytes: 150, ExhaustionDate: "2026-03-25"}
			}, KindPlanProjection, "warning", "test:plan-projection:2026-03-01", "2026-03-25",
		},
		"internet down": {
			func(s *Snapshot) {
				s.Network = qualityReadings(5, func(r *networkquality.Reading) { r.InternetReachable = false })
			}, KindNetworkDegraded, "critical", "test:network:internet", "upstream",
		},
		"outside DNS blocked": {
			func(s *Snapshot) {
				s.Network = qualityReadings(5, func(r *networkquality.Reading) { r.DNSReachable = false })
			}, KindNetworkDegraded, "warning", "test:network:dns", "DNS resolver",
		},
		"internet slow": {
			func(s *Snapshot) {
				s.Network = qualityReadings(5, func(r *networkquality.Reading) { r.InternetLatencyMS = &latency })
			}, KindNetworkDegraded, "warning", "test:network:latency", "350 ms",
		},
		"new device": {
			func(s *Snapshot) { s.NewDevices = []store.NewDevice{{ID: 7, Name: "Test phone"}} },
			KindDeviceNew, "info", "test:device:7", "Test phone",
		},
		"counter reset": {
			func(s *Snapshot) {
				s.Events = []store.CollectorEvent{{ID: 9, EventType: "counter_reset", MaintenanceWindowID: &windowID}}
			}, KindCounterReset, "warning", "test:event:9", "counters were reset",
		},
		"collection gap": {
			func(s *Snapshot) {
				s.Events = []store.CollectorEvent{{ID: 10, EventType: "collection_recovered", Message: "Resumed after 2h."}}
			}, KindCollectionGap, "warning", "test:event:10", "Resumed after 2h.",
		},
		"device collection failed": {
			func(s *Snapshot) {
				s.Events = []store.CollectorEvent{{ID: 11, EventType: "device_collection_failed", Message: "bad page"}}
			}, KindDeviceCollectionFailed, "warning", "test:event:11", "bad page",
		},
		"report ready": {
			func(s *Snapshot) {
				s.Events = []store.CollectorEvent{{ID: 12, EventType: "report_ready", Message: "weekly report"}}
			}, KindReportReady, "info", "test:event:12", "weekly report",
		},
		"unmapped event": {change: func(s *Snapshot) { s.Events = []store.CollectorEvent{{ID: 13, EventType: "collection_failed"}} }},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			snapshot := healthySnapshot()
			test.change(&snapshot)
			got := Evaluate(snapshot)
			if len(got.Unknown) != 0 {
				t.Fatalf("unknown = %v, want none", got.Unknown)
			}
			if test.kind == "" {
				if len(got.Candidates) != 0 {
					t.Fatalf("candidates = %+v, want none", got.Candidates)
				}
				return
			}
			if len(got.Candidates) != 1 {
				t.Fatalf("candidates = %+v, want one", got.Candidates)
			}
			c := got.Candidates[0]
			if c.Kind != test.kind || c.Severity != test.severity || c.DedupeKey != test.key || !strings.Contains(c.Message, test.message) {
				t.Fatalf("candidate = %+v", c)
			}
		})
	}
}

func TestNetworkStateIsUnknownWithoutRecentReadings(t *testing.T) {
	snapshot := healthySnapshot()
	for name, age := range map[string]time.Duration{"missing": 0, "old": 16 * time.Minute} {
		if age == 0 {
			snapshot.Network = nil
		} else {
			snapshot.Network = []networkquality.Reading{{RecordedAt: testNow.Add(-age)}}
		}
		if got := Evaluate(snapshot); len(got.Unknown) != 1 || got.Unknown[0] != KindNetworkDegraded {
			t.Errorf("%s: unknown = %v", name, got.Unknown)
		}
	}
}

func TestProjectPlan(t *testing.T) {
	start, end := billingCycle(testNow, 25)
	if start.Format(time.DateOnly) != "2026-02-25" || end.Format(time.DateOnly) != "2026-03-25" {
		t.Fatalf("cycle = %s to %s", start, end)
	}
	midpoint := start.Add(end.Sub(start) / 2)
	got := projectPlan(store.DataPlan{AllowanceBytes: 100}, 100, midpoint, start, end)
	if got.ProjectedBytes != 200 || got.ExhaustionDate != "2026-03-11" {
		t.Fatalf("plan = %+v", got)
	}
	early := projectPlan(store.DataPlan{AllowanceBytes: 100}, 50, start.Add(time.Hour), start, end)
	if early.ProjectedBytes != 0 || early.UsedBytes != 50 {
		t.Fatalf("plan one hour into the cycle = %+v, want no projection", early)
	}
}

func TestPlanProjectionResolvesWithMargin(t *testing.T) {
	snapshot := healthySnapshot()
	open := []store.Alert{{ID: 1, Kind: KindPlanProjection, DedupeKey: "test:plan-projection:2026-03-01"}}
	for projected, want := range map[int64]struct{ opened, resolved int }{
		101: {1, 0}, 100: {0, 0}, 96: {0, 0}, 95: {0, 1}, 0: {0, 1},
	} {
		snapshot.Plan = PlanUsage{CycleStart: "2026-03-01", AllowanceBytes: 100, ProjectedBytes: projected}
		evaluation := Evaluate(snapshot)
		fresh, err := planChanges("test", nil, evaluation, nil, testNow)
		if err != nil {
			t.Fatal(err)
		}
		existing, err := planChanges("test", open, evaluation, nil, testNow)
		if err != nil {
			t.Fatal(err)
		}
		if len(fresh.changes.Open) != want.opened || len(existing.changes.Resolve) != want.resolved {
			t.Errorf("projected %d: opened %d, resolved %d, want %+v", projected,
				len(fresh.changes.Open), len(existing.changes.Resolve), want)
		}
	}
}
