package collector

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
	"github.com/local/mtn-fibrex/api/internal/store"
)

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		name     string
		duration time.Duration
		want     string
	}{
		{name: "seconds", duration: 42 * time.Second, want: "42s"},
		{name: "minutes", duration: 17*time.Minute + 38*time.Second, want: "17m"},
		{name: "hours", duration: 3*time.Hour + 12*time.Minute, want: "3h 12m"},
		{name: "days", duration: 26*time.Hour + 7*time.Minute, want: "1d 2h 7m"},
		{name: "negative", duration: -time.Minute, want: "0s"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := formatDuration(test.duration); got != test.want {
				t.Fatalf("formatDuration(%s) = %q, want %q", test.duration, got, test.want)
			}
		})
	}
}

// fakeAdapter returns fixed results for each capability; unused methods panic via the
// embedded nil interface.
type fakeAdapter struct {
	router.Adapter
	wanErr      error
	devicesErr  error
	countersErr error
}

func (a *fakeAdapter) ConnectionCounters(context.Context) (router.TrafficCounters, error) {
	return router.TrafficCounters{RecordedAt: time.Now()}, a.wanErr
}

func (a *fakeAdapter) ConnectedDevices(context.Context) ([]router.Device, error) {
	return nil, a.devicesErr
}

func (a *fakeAdapter) DeviceCounters(context.Context) ([]router.DeviceTrafficCounters, error) {
	return nil, a.countersErr
}

type fakeStore struct {
	readings int
	events   []string
	statuses []store.WorkerStatus
	// devicesAt and countersAt are the timestamps of the last device writes.
	devicesAt, countersAt time.Time
}

func (s *fakeStore) RecordConnectionReading(context.Context, string, router.TrafficCounters) error {
	s.readings++
	return nil
}

func (s *fakeStore) RecordDevices(_ context.Context, _ []router.Device, recordedAt time.Time) error {
	s.devicesAt = recordedAt
	return nil
}

func (s *fakeStore) RecordDeviceCounters(_ context.Context, _ string, _ []router.DeviceTrafficCounters, snapshotAt time.Time) error {
	s.countersAt = snapshotAt
	return nil
}

func (s *fakeStore) RecordCollectorEvent(_ context.Context, eventType, _ string) error {
	s.events = append(s.events, eventType)
	return nil
}

func (s *fakeStore) RecordCollectorEventAt(_ context.Context, eventType, _ string, _ time.Time) error {
	s.events = append(s.events, eventType)
	return nil
}

func (s *fakeStore) UpdateWorkerStatus(_ context.Context, status store.WorkerStatus) error {
	s.statuses = append(s.statuses, status)
	return nil
}

func newTestCollector(adapter *fakeAdapter, repository *fakeStore) *Collector {
	return &Collector{
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		readings: repository,
		adapter:  adapter,
		source:   "test",
		interval: time.Minute,
	}
}

func countEvents(events []string, eventType string) int {
	count := 0
	for _, event := range events {
		if event == eventType {
			count++
		}
	}
	return count
}

func TestDeviceCountersShareDeviceListTimestamp(t *testing.T) {
	repository := &fakeStore{}
	collector := newTestCollector(&fakeAdapter{}, repository)

	if err := collector.collect(context.Background()); err != nil {
		t.Fatalf("collect: %v", err)
	}
	if repository.devicesAt.IsZero() || !repository.countersAt.Equal(repository.devicesAt) {
		t.Fatalf("counters stored at %s, want device list timestamp %s",
			repository.countersAt, repository.devicesAt)
	}
}

func TestDeviceFailureDoesNotFailCollection(t *testing.T) {
	adapter := &fakeAdapter{devicesErr: errors.New("device list timeout")}
	repository := &fakeStore{}
	collector := newTestCollector(adapter, repository)

	for range 3 {
		if delay := collector.runCollection(context.Background()); delay != time.Minute {
			t.Fatalf("runCollection delay = %s, want full interval without backoff", delay)
		}
	}

	if collector.status.ConsecutiveFailures != 0 {
		t.Fatalf("ConsecutiveFailures = %d, want 0", collector.status.ConsecutiveFailures)
	}
	if collector.status.LastSuccessAt == nil {
		t.Fatal("LastSuccessAt is nil, want WAN success recorded")
	}
	if repository.readings != 3 {
		t.Fatalf("stored WAN readings = %d, want 3", repository.readings)
	}
	if got := countEvents(repository.events, "device_collection_failed"); got != 1 {
		t.Fatalf("device_collection_failed events = %d, want 1 (events: %v)", got, repository.events)
	}
	for _, eventType := range []string{"collection_failed", "collection_interrupted"} {
		if got := countEvents(repository.events, eventType); got != 0 {
			t.Fatalf("%s events = %d, want 0", eventType, got)
		}
	}
}

func TestDeviceRecoveryRecordedOnce(t *testing.T) {
	adapter := &fakeAdapter{countersErr: errors.New("counter page unavailable")}
	repository := &fakeStore{}
	collector := newTestCollector(adapter, repository)

	collector.runCollection(context.Background())
	adapter.countersErr = nil
	collector.runCollection(context.Background())
	collector.runCollection(context.Background())

	want := []string{"device_collection_failed", "device_collection_recovered"}
	if strings.Join(repository.events, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", repository.events, want)
	}
}

func TestUnsupportedDeviceCapabilitiesAreNotFailures(t *testing.T) {
	adapter := &fakeAdapter{
		devicesErr:  router.ErrCapabilityUnsupported,
		countersErr: router.ErrCapabilityUnsupported,
	}
	repository := &fakeStore{}
	collector := newTestCollector(adapter, repository)

	collector.runCollection(context.Background())

	if len(repository.events) != 0 {
		t.Fatalf("events = %v, want none", repository.events)
	}
}

func TestWANFailureStillBacksOff(t *testing.T) {
	adapter := &fakeAdapter{wanErr: errors.New("router unreachable")}
	repository := &fakeStore{}
	collector := newTestCollector(adapter, repository)

	if delay := collector.runCollection(context.Background()); delay != 5*time.Second {
		t.Fatalf("runCollection delay = %s, want 5s backoff", delay)
	}
	if collector.status.ConsecutiveFailures != 1 {
		t.Fatalf("ConsecutiveFailures = %d, want 1", collector.status.ConsecutiveFailures)
	}
	if got := countEvents(repository.events, "collection_failed"); got != 1 {
		t.Fatalf("collection_failed events = %d, want 1", got)
	}
	if got := countEvents(repository.events, "device_collection_failed"); got != 0 {
		t.Fatalf("device_collection_failed events = %d, want 0", got)
	}
}
