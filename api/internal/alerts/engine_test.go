package alerts

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
	"github.com/local/mtn-fibrex/api/internal/store"
)

// fakeRepository keeps alerts in memory with the store's open-dedupe behaviour.
type fakeRepository struct {
	alerts      []store.Alert
	maintenance *store.MaintenanceWindow
	worker      store.WorkerStatus
	latest      time.Time
	devices     []store.NewDevice
	devicesFrom time.Time
	applyErr    error
}

func (f *fakeRepository) ActiveMaintenance(context.Context, string) (*store.MaintenanceWindow, error) {
	return f.maintenance, nil
}
func (f *fakeRepository) AlertBaseline(context.Context, string) (time.Time, error) {
	return testNow.Add(-time.Hour), nil
}
func (f *fakeRepository) GetDataPlan(context.Context) (store.DataPlan, error) {
	return store.DataPlan{}, nil
}
func (f *fakeRepository) GetWorkerStatus(context.Context, string) (*store.WorkerStatus, error) {
	return &f.worker, nil
}
func (f *fakeRepository) LatestReadingTime(context.Context, string) (*time.Time, error) {
	return &f.latest, nil
}
func (f *fakeRepository) RecentNetworkQuality(context.Context, string, int) ([]networkquality.Reading, error) {
	return nil, nil
}
func (f *fakeRepository) SummarizeUsage(context.Context, string, time.Time, time.Time) (store.UsageSummary, error) {
	return store.UsageSummary{}, nil
}
func (f *fakeRepository) UnalertedEvents(context.Context, string, string, string, []string, time.Time) ([]store.CollectorEvent, error) {
	return nil, nil
}
func (f *fakeRepository) UnalertedDevices(_ context.Context, _ string, since time.Time) ([]store.NewDevice, error) {
	f.devicesFrom = since
	devices := f.devices
	f.devices = nil
	return devices, nil
}
func (f *fakeRepository) OpenAlerts(context.Context, string) ([]store.Alert, error) {
	open := []store.Alert{}
	for _, alert := range f.alerts {
		if alert.ResolvedAt == nil {
			open = append(open, alert)
		}
	}
	return open, nil
}
func (f *fakeRepository) ApplyAlertChanges(_ context.Context, changes store.AlertChanges, now time.Time) (opened, resolved []store.Alert, err error) {
	if f.applyErr != nil {
		return nil, nil, f.applyErr
	}
	for _, id := range changes.Resolve {
		f.alerts[id-1].ResolvedAt = &now
		resolved = append(resolved, f.alerts[id-1])
	}
	for _, alert := range changes.Refresh {
		f.alerts[alert.ID-1] = alert
	}
	for _, alert := range changes.Open {
		alert.ID, alert.FirstSeenAt, alert.LastSeenAt = int64(len(f.alerts)+1), now, now
		f.alerts = append(f.alerts, alert)
		opened = append(opened, alert)
	}
	return opened, resolved, nil
}

type fakeNotifier struct{ sent []string }

func (f *fakeNotifier) Notify(_ context.Context, event string, alert store.Alert) error {
	f.sent = append(f.sent, event+" "+alert.Kind)
	return nil
}

type harness struct {
	t          *testing.T
	repository *fakeRepository
	notifier   *fakeNotifier
	engine     *Engine
	now        time.Time
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, repository: &fakeRepository{}, notifier: &fakeNotifier{}, now: testNow}
	h.engine = NewEngine(slog.New(slog.NewTextHandler(io.Discard, nil)), h.repository, Options{
		Source: "test", CollectionInterval: time.Minute, QualityInterval: 5 * time.Minute,
		Timezone: time.UTC, Notifier: h.notifier,
	})
	h.engine.now = func() time.Time { return h.now }
	return h
}

// pass advances the clock, evaluates once and checks what was delivered.
func (h *harness) pass(advance time.Duration, want ...string) {
	h.t.Helper()
	h.now = h.now.Add(advance)
	h.repository.latest = h.now
	h.notifier.sent = nil
	if err := h.engine.RunOnce(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	if !reflect.DeepEqual(h.notifier.sent, want) {
		h.t.Fatalf("delivered %v, want %v", h.notifier.sent, want)
	}
}

func TestConditionOpensOnceResolvesAndReopens(t *testing.T) {
	h := newHarness(t)
	h.repository.worker.ConsecutiveFailures = 1
	h.pass(0, "alert.opened collector_failed")
	h.repository.worker.ConsecutiveFailures = 2
	h.repository.worker.LastError = "second failure"
	h.pass(time.Minute)
	if len(h.repository.alerts) != 1 {
		t.Fatalf("alerts = %+v, want one", h.repository.alerts)
	}
	alert := h.repository.alerts[0]
	if alert.Message != "second failure" || !alert.FirstSeenAt.Equal(testNow) || !alert.LastSeenAt.Equal(h.now) {
		t.Fatalf("alert was not refreshed: %+v", alert)
	}
	h.repository.worker.ConsecutiveFailures = 0
	h.pass(time.Minute, "alert.resolved collector_failed")
	h.pass(time.Minute)
	h.repository.worker.ConsecutiveFailures = 1
	h.pass(time.Minute, "alert.opened collector_failed")
	if len(h.repository.alerts) != 2 {
		t.Fatalf("alerts = %d, want 2", len(h.repository.alerts))
	}
}

func TestMaintenanceSuppressesDelivery(t *testing.T) {
	h := newHarness(t)
	h.repository.maintenance = &store.MaintenanceWindow{ID: 3}
	h.repository.worker.ConsecutiveFailures = 1
	h.pass(0)
	alert := h.repository.alerts[0]
	if !alert.Suppressed || alert.MaintenanceWindowID == nil || *alert.MaintenanceWindowID != 3 {
		t.Fatalf("alert = %+v, want suppressed by window 3", alert)
	}
	h.repository.worker.ConsecutiveFailures = 0
	h.pass(time.Minute)

	// A failure that outlives the window is announced when the window ends.
	h.repository.worker.ConsecutiveFailures = 1
	h.pass(time.Minute)
	h.repository.maintenance = nil
	h.pass(time.Minute, "alert.opened collector_failed")
	h.pass(time.Minute)
	h.repository.worker.ConsecutiveFailures = 0
	h.pass(time.Minute, "alert.resolved collector_failed")
}

func TestNoticeExpiresSilently(t *testing.T) {
	h := newHarness(t)
	h.repository.devices = []store.NewDevice{{ID: 1, Name: "Test phone", FirstSeenAt: testNow}}
	h.pass(0, "alert.opened device_new")
	if want := testNow.Add(-time.Hour); !h.repository.devicesFrom.Equal(want) {
		t.Fatalf("devices since %s, want the baseline %s", h.repository.devicesFrom, want)
	}
	h.pass(23 * time.Hour)
	if h.repository.alerts[0].ResolvedAt != nil {
		t.Fatal("notice resolved before its TTL")
	}
	h.pass(time.Hour)
	if h.repository.alerts[0].ResolvedAt == nil {
		t.Fatal("notice still open after its TTL")
	}
}

func TestUnknownStateKeepsAlertOpen(t *testing.T) {
	open := []store.Alert{{ID: 1, Kind: KindNetworkDegraded, DedupeKey: "test:network:internet"}}
	plan, err := planChanges("test", open, Evaluation{Unknown: []string{KindNetworkDegraded}}, nil, testNow)
	if err != nil || len(plan.changes.Resolve) != 0 {
		t.Fatalf("plan = %+v, err = %v, want no changes", plan, err)
	}
}

func TestNothingIsDeliveredWhenStoringFails(t *testing.T) {
	h := newHarness(t)
	h.repository.latest = testNow
	h.repository.worker.ConsecutiveFailures = 1
	h.repository.applyErr = errors.New("database unavailable")
	if err := h.engine.RunOnce(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	if len(h.notifier.sent) != 0 {
		t.Fatalf("delivered %v, want nothing", h.notifier.sent)
	}
	h.repository.applyErr = nil
	h.pass(time.Minute, "alert.opened collector_failed")
}
