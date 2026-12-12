package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
	"github.com/local/mtn-fibrex/api/internal/store"
)

const (
	// EvaluationInterval is how often the worker evaluates the rules.
	EvaluationInterval = time.Minute
	// noticeTTL is how long a notice stays open, and how far back new ones are looked for.
	noticeTTL = 24 * time.Hour
	// deliveryBudget bounds the time one evaluation may spend on webhook calls.
	deliveryBudget = 45 * time.Second
	// minProjectionElapsed is how much of a cycle must pass before usage is extrapolated; the
	// first hours would otherwise turn one large download into a false projection alert.
	minProjectionElapsed = 24 * time.Hour
	// networkHistoryLimit matches the history the worker replays to record quality events.
	networkHistoryLimit = 288
)

// Delivery events sent to the notifier.
const (
	EventOpened   = "alert.opened"
	EventResolved = "alert.resolved"
)

// Repository is the persistence the engine needs; *store.Store implements it.
type Repository interface {
	ActiveMaintenance(ctx context.Context, source string) (*store.MaintenanceWindow, error)
	AlertBaseline(ctx context.Context, source string) (time.Time, error)
	ApplyAlertChanges(ctx context.Context, changes store.AlertChanges, now time.Time) (opened, resolved []store.Alert, err error)
	GetDataPlan(ctx context.Context) (store.DataPlan, error)
	GetWorkerStatus(ctx context.Context, source string) (*store.WorkerStatus, error)
	LatestReadingTime(ctx context.Context, source string) (*time.Time, error)
	OpenAlerts(ctx context.Context, source string) ([]store.Alert, error)
	RecentNetworkQuality(ctx context.Context, source string, limit int) ([]networkquality.Reading, error)
	SummarizeUsage(ctx context.Context, source string, start, end time.Time) (store.UsageSummary, error)
	UnalertedDevices(ctx context.Context, keyPrefix string, since time.Time) ([]store.NewDevice, error)
	UnalertedEvents(ctx context.Context, source, keyPrefix, outageKind string, types []string, since time.Time) ([]store.CollectorEvent, error)
}

// Notifier delivers an alert transition outside the dashboard.
type Notifier interface {
	Notify(ctx context.Context, event string, alert store.Alert) error
}

// Options configures an Engine.
type Options struct {
	Source             string
	CollectionInterval time.Duration
	QualityInterval    time.Duration
	Timezone           *time.Location
	// Notifier is optional; without one, alerts are only stored.
	Notifier Notifier
}

// Engine evaluates the alert rules for one source. The worker's per-source lock guarantees a
// single engine per source. Not safe for concurrent use.
type Engine struct {
	logger     *slog.Logger
	repository Repository
	options    Options
	now        func() time.Time
}

// NewEngine returns an engine for options.Source.
func NewEngine(logger *slog.Logger, repository Repository, options Options) *Engine {
	return &Engine{logger: logger, repository: repository, options: options, now: time.Now}
}

// Run evaluates the rules every interval until ctx is cancelled. The first pass waits one
// interval so a starting collector can save a reading first. For the same reason a pass is
// skipped after the host was asleep, which would otherwise raise a false stale alert.
func (e *Engine) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// Round(0) drops the monotonic reading, which may not advance while the host sleeps.
	previous := e.now().Round(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := e.now().Round(0)
			// Readings count as stale after two collection intervals, so any pause longer than
			// one is enough to make the last reading look stale before the collector catches up.
			slept := now.Sub(previous) > interval+e.options.CollectionInterval
			previous = now
			if slept {
				continue
			}
			if err := e.RunOnce(ctx); err != nil && ctx.Err() == nil {
				e.logger.Error("evaluate alerts", "source", e.options.Source, "error", err)
			}
			// Evaluation itself may be slow; only time spent waiting counts as sleep.
			previous = e.now().Round(0)
		}
	}
}

// RunOnce evaluates the rules, stores the resulting changes and delivers them. Nothing is
// delivered unless the changes were stored, so a failed pass is simply repeated by the next.
// A delivery that still fails after its retry is logged and not attempted again.
func (e *Engine) RunOnce(ctx context.Context) error {
	now := e.now().In(e.options.Timezone)
	snapshot, err := e.snapshot(ctx, now)
	if err != nil {
		return err
	}
	open, err := e.repository.OpenAlerts(ctx, e.options.Source)
	if err != nil {
		return err
	}
	maintenance, err := e.repository.ActiveMaintenance(ctx, e.options.Source)
	if err != nil {
		return err
	}
	plan, err := planChanges(e.options.Source, open, Evaluate(snapshot), maintenance, now)
	if err != nil {
		return err
	}
	opened, resolved, err := e.repository.ApplyAlertChanges(ctx, plan.changes, now)
	if err != nil {
		return err
	}
	// Alerts raised during maintenance are announced once it ends, if they are still open.
	e.deliver(ctx, append(opened, plan.released...), resolved)
	return nil
}

func (e *Engine) snapshot(ctx context.Context, now time.Time) (Snapshot, error) {
	source := e.options.Source
	s := Snapshot{
		Now: now, Source: source,
		CollectionInterval: e.options.CollectionInterval,
		QualityInterval:    e.options.QualityInterval,
	}
	baseline, err := e.repository.AlertBaseline(ctx, source)
	if err != nil {
		return s, err
	}
	since := now.Add(-noticeTTL)
	if baseline.After(since) {
		since = baseline
	}
	if s.Worker, err = e.repository.GetWorkerStatus(ctx, source); err != nil {
		return s, fmt.Errorf("load worker status: %w", err)
	}
	if s.LatestReadingAt, err = e.repository.LatestReadingTime(ctx, source); err != nil {
		return s, err
	}
	if s.Network, err = e.repository.RecentNetworkQuality(ctx, source, networkHistoryLimit); err != nil {
		return s, fmt.Errorf("load network quality: %w", err)
	}
	if s.NewDevices, err = e.repository.UnalertedDevices(ctx, deviceKeyPrefix(source), since); err != nil {
		return s, err
	}
	if s.Events, err = e.repository.UnalertedEvents(
		ctx, source, eventKeyPrefix(source), KindCollectorFailed, noticeEventTypes(), since,
	); err != nil {
		return s, err
	}
	dataPlan, err := e.repository.GetDataPlan(ctx)
	if err != nil {
		return s, err
	}
	if dataPlan.AllowanceBytes <= 0 {
		return s, nil
	}
	start, end := billingCycle(now, dataPlan.BillingDay)
	usage, err := e.repository.SummarizeUsage(ctx, source, start, end)
	if err != nil {
		return s, fmt.Errorf("summarize plan usage: %w", err)
	}
	s.Plan = projectPlan(dataPlan, usage.DownloadBytes+usage.UploadBytes, now, start, end)
	return s, nil
}

// billingCycle returns the cycle containing now, as GET /api/v1/usage/plan does.
func billingCycle(now time.Time, billingDay int) (start, end time.Time) {
	start = time.Date(now.Year(), now.Month(), billingDay, 0, 0, 0, 0, now.Location())
	if now.Before(start) {
		start = start.AddDate(0, -1, 0)
	}
	return start, start.AddDate(0, 1, 0)
}

// projectPlan extrapolates used bytes linearly to the end of the cycle, once
// minProjectionElapsed of it has passed.
func projectPlan(plan store.DataPlan, used int64, now, start, end time.Time) PlanUsage {
	usage := PlanUsage{
		CycleStart:     start.Format(time.DateOnly),
		AllowanceBytes: plan.AllowanceBytes,
		UsedBytes:      used,
		Thresholds:     plan.AlertThresholds,
	}
	if now.Sub(start) < minProjectionElapsed {
		return usage
	}
	elapsed := now.Sub(start).Seconds() / end.Sub(start).Seconds()
	usage.ProjectedBytes = int64(float64(used) / elapsed)
	if usage.ProjectedBytes > plan.AllowanceBytes {
		share := float64(plan.AllowanceBytes) / float64(usage.ProjectedBytes)
		usage.ExhaustionDate = start.Add(time.Duration(float64(end.Sub(start)) * share)).Format(time.DateOnly)
	}
	return usage
}

type changePlan struct {
	changes store.AlertChanges
	// released holds refreshed alerts whose suppression ended with the maintenance window.
	released []store.Alert
}

// planChanges compares the open alerts with the evaluation and decides what to open, refresh
// and resolve. Conditions resolve when they are no longer reported; notices after noticeTTL.
func planChanges(
	source string, open []store.Alert, evaluation Evaluation,
	maintenance *store.MaintenanceWindow, now time.Time,
) (changePlan, error) {
	var plan changePlan
	openByKey := make(map[string]store.Alert, len(open))
	for _, alert := range open {
		openByKey[alert.DedupeKey] = alert
	}
	reported := make(map[string]bool, len(evaluation.Candidates))
	for _, candidate := range evaluation.Candidates {
		data, err := json.Marshal(candidate.Data)
		if err != nil {
			return plan, fmt.Errorf("encode %s alert data: %w", candidate.Kind, err)
		}
		reported[candidate.DedupeKey] = true
		alert, exists := openByKey[candidate.DedupeKey]
		alert.Source, alert.Kind, alert.DedupeKey = source, candidate.Kind, candidate.DedupeKey
		alert.Severity, alert.Title, alert.Message = candidate.Severity, candidate.Title, candidate.Message
		alert.Data = data
		if exists {
			alert.LastSeenAt = now
			if alert.Suppressed && maintenance == nil {
				alert.Suppressed, alert.MaintenanceWindowID = false, nil
				plan.released = append(plan.released, alert)
			}
			plan.changes.Refresh = append(plan.changes.Refresh, alert)
			continue
		}
		alert.MaintenanceWindowID = candidate.MaintenanceWindowID
		if maintenance != nil {
			alert.MaintenanceWindowID = &maintenance.ID
		}
		alert.Suppressed = alert.MaintenanceWindowID != nil
		plan.changes.Open = append(plan.changes.Open, alert)
	}
	for _, alert := range open {
		if reported[alert.DedupeKey] || slices.Contains(evaluation.Unknown, alert.Kind) {
			continue
		}
		if isCondition(alert.Kind) || now.Sub(alert.FirstSeenAt) >= noticeTTL {
			plan.changes.Resolve = append(plan.changes.Resolve, alert.ID)
		}
	}
	return plan, nil
}

func isCondition(kind string) bool {
	switch kind {
	case KindCollectorFailed, KindPlanThreshold, KindPlanProjection, KindNetworkDegraded:
		return true
	default:
		return false
	}
}

func (e *Engine) deliver(ctx context.Context, opened, resolved []store.Alert) {
	if e.options.Notifier == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, deliveryBudget)
	defer cancel()
	send := func(event string, alert store.Alert) {
		if alert.Suppressed {
			return
		}
		if err := e.options.Notifier.Notify(ctx, event, alert); err != nil {
			e.logger.Error("deliver alert", "event", event, "alertId", alert.ID, "kind", alert.Kind, "error", err)
		}
	}
	for _, alert := range resolved {
		// A notice only expires; nothing recovered, so there is nothing to announce.
		if isCondition(alert.Kind) {
			send(EventResolved, alert)
		}
	}
	for _, alert := range opened {
		send(EventOpened, alert)
	}
}
