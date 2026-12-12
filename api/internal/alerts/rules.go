// Package alerts evaluates alert rules on the server, so alerts exist and are delivered
// whether or not a dashboard is open (BUG-23).
package alerts

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/local/mtn-fibrex/api/internal/networkquality"
	"github.com/local/mtn-fibrex/api/internal/store"
)

// Alert kinds. Conditions stay open until they clear; notices report something that happened
// once and close by themselves after noticeTTL.
const (
	KindCollectorFailed        = "collector_failed"
	KindPlanThreshold          = "plan_threshold"
	KindPlanProjection         = "plan_projection"
	KindNetworkDegraded        = "network_degraded"
	KindDeviceNew              = "device_new"
	KindCounterReset           = "counter_reset"
	KindCollectionGap          = "collection_gap"
	KindDeviceCollectionFailed = "device_collection_failed"
	KindReportReady            = "report_ready"
)

// projectionClearRatio is the share of the allowance the projection must fall to before an
// open projection alert resolves. Usage hovering around the allowance would otherwise open and
// resolve the alert, and call the webhook, over and over.
const projectionClearRatio = 0.95

const (
	severityInfo     = "info"
	severityWarning  = "warning"
	severityCritical = "critical"
)

// eventRule describes the notice raised for one collector event type.
type eventRule struct {
	kind, severity, title, fallback string
}

// eventRules maps collector event types to notices. Failure and network-quality events are
// absent because the collector and network conditions already cover them.
var eventRules = map[string]eventRule{
	"counter_reset": {
		KindCounterReset, severityWarning, "Router counters reset",
		"The router restarted or its counters were reset; usage for that interval was estimated.",
	},
	"collection_recovered": {
		KindCollectionGap, severityWarning, "Collection was interrupted",
		"Collection resumed after a gap without readings.",
	},
	"device_collection_failed": {
		KindDeviceCollectionFailed, severityWarning, "Device data could not be collected",
		"WAN readings were saved, but device data could not be collected.",
	},
	"report_ready": {
		KindReportReady, severityInfo, "Usage report ready", "A scheduled usage report is ready.",
	},
}

func noticeEventTypes() []string {
	types := make([]string, 0, len(eventRules))
	for eventType := range eventRules {
		types = append(types, eventType)
	}
	slices.Sort(types)
	return types
}

// PlanUsage is the current billing cycle's usage against the configured allowance.
type PlanUsage struct {
	CycleStart     string
	AllowanceBytes int64
	UsedBytes      int64
	// ProjectedBytes is the end-of-cycle estimate, or 0 while it is too early to tell.
	ProjectedBytes int64
	// ExhaustionDate is when the allowance runs out at the current rate, or "".
	ExhaustionDate string
	Thresholds     []int32
}

// Snapshot is everything the rules look at, so evaluation needs no I/O.
type Snapshot struct {
	Now                time.Time
	Source             string
	CollectionInterval time.Duration
	QualityInterval    time.Duration
	Worker             *store.WorkerStatus
	LatestReadingAt    *time.Time
	Plan               PlanUsage
	// Network holds recent quality readings, oldest first.
	Network []networkquality.Reading
	// NewDevices and Events hold only items that have not raised an alert yet.
	NewDevices []store.NewDevice
	Events     []store.CollectorEvent
}

// Candidate is an alert that should be open according to the rules.
type Candidate struct {
	Kind      string
	Severity  string
	Title     string
	Message   string
	DedupeKey string
	// MaintenanceWindowID is set when the underlying event was recorded during maintenance.
	MaintenanceWindowID *int64
	Data                map[string]any
}

// Evaluation is the result of running every rule over one snapshot.
type Evaluation struct {
	Candidates []Candidate
	// Unknown lists condition kinds that could not be judged; their open alerts are kept.
	Unknown []string
}

// Evaluate runs every rule over snapshot.
func Evaluate(snapshot Snapshot) Evaluation {
	var result Evaluation
	result.Candidates = append(result.Candidates, collectorRule(snapshot)...)
	result.Candidates = append(result.Candidates, planRules(snapshot)...)
	if projectionUndecided(snapshot.Plan) {
		result.Unknown = append(result.Unknown, KindPlanProjection)
	}
	network, known := networkRule(snapshot)
	if !known {
		result.Unknown = append(result.Unknown, KindNetworkDegraded)
	}
	result.Candidates = append(result.Candidates, network...)
	result.Candidates = append(result.Candidates, deviceRule(snapshot)...)
	result.Candidates = append(result.Candidates, eventRulesFor(snapshot)...)
	return result
}

// collectorRule matches the "error" and "stale" collector states of GET /api/v1/status. A
// stopped worker cannot report itself; the gap is reported when it resumes.
func collectorRule(s Snapshot) []Candidate {
	candidate := Candidate{
		Kind:      KindCollectorFailed,
		Severity:  severityCritical,
		Title:     "Collector needs attention",
		DedupeKey: s.Source + ":collector",
	}
	switch {
	case s.Worker != nil && s.Worker.ConsecutiveFailures > 0:
		candidate.Message = s.Worker.LastError
		if candidate.Message == "" {
			candidate.Message = "The router could not be read."
		}
		candidate.Data = map[string]any{"state": "error"}
	case s.LatestReadingAt != nil && s.Now.Sub(*s.LatestReadingAt) > 2*s.CollectionInterval:
		candidate.Message = "No reading has been saved since " +
			s.LatestReadingAt.In(s.Now.Location()).Format("2 Jan 2006 15:04 MST") + "."
		if s.Worker != nil && s.Worker.LastError != "" {
			candidate.Message += " " + s.Worker.LastError
		}
		candidate.Data = map[string]any{"state": "stale", "latestReadingAt": s.LatestReadingAt.UTC()}
	case s.LatestReadingAt == nil && s.Worker != nil && s.Worker.LastError != "":
		// A new installation that cannot reach the router waits without counting failures.
		candidate.Message = s.Worker.LastError
		candidate.Data = map[string]any{"state": "error"}
	default:
		return nil
	}
	return []Candidate{candidate}
}

func planRules(s Snapshot) []Candidate {
	plan := s.Plan
	if plan.AllowanceBytes <= 0 {
		return nil
	}
	var candidates []Candidate
	percentage := float64(plan.UsedBytes) * 100 / float64(plan.AllowanceBytes)
	reached := int32(0)
	for _, threshold := range plan.Thresholds {
		if percentage >= float64(threshold) {
			reached = max(reached, threshold)
		}
	}
	if reached > 0 {
		severity := severityWarning
		if reached >= 90 {
			severity = severityCritical
		}
		candidates = append(candidates, Candidate{
			Kind:     KindPlanThreshold,
			Severity: severity,
			Title:    fmt.Sprintf("%d%% data-plan threshold reached", reached),
			Message: fmt.Sprintf("You have used %.1f%% of this billing cycle’s allowance.",
				percentage),
			DedupeKey: fmt.Sprintf("%s:plan-threshold:%s:%d", s.Source, plan.CycleStart, reached),
			Data:      map[string]any{"threshold": reached, "cycleStart": plan.CycleStart},
		})
	}
	if plan.ProjectedBytes > plan.AllowanceBytes {
		message := "Current usage is projected to exceed the configured allowance."
		if plan.ExhaustionDate != "" {
			message = "At the current rate, the allowance may finish around " + plan.ExhaustionDate + "."
		}
		candidates = append(candidates, Candidate{
			Kind:      KindPlanProjection,
			Severity:  severityWarning,
			Title:     "Allowance projected to run out early",
			Message:   message,
			DedupeKey: fmt.Sprintf("%s:plan-projection:%s", s.Source, plan.CycleStart),
			Data:      map[string]any{"cycleStart": plan.CycleStart},
		})
	}
	return candidates
}

// projectionUndecided reports whether the projection is within the allowance, but too close to
// it to resolve an open projection alert.
func projectionUndecided(plan PlanUsage) bool {
	return plan.ProjectedBytes <= plan.AllowanceBytes &&
		float64(plan.ProjectedBytes) > projectionClearRatio*float64(plan.AllowanceBytes)
}

// networkRule replays recent readings through the debounced tracker. It reports false when
// the newest reading is missing or too old to say anything about the current state.
func networkRule(s Snapshot) ([]Candidate, bool) {
	if len(s.Network) == 0 ||
		s.Now.Sub(s.Network[len(s.Network)-1].RecordedAt) > 3*s.QualityInterval {
		return nil, false
	}
	tracker := networkquality.NewTracker(nil)
	var last networkquality.Event
	for _, reading := range s.Network {
		for _, event := range tracker.Observe(reading) {
			last = event
		}
	}
	issue := tracker.Confirmed()
	if issue == "" {
		return nil, true
	}
	severity, title := severityCritical, "Network problem detected"
	switch issue {
	case "gateway":
		title = "Router web server unreachable"
	case "internet":
		title = "Internet unreachable"
	case "dns":
		// Only the check's own resolver is known to fail, and internet targets still answer.
		// Networks that block outside DNS look like this, so it is not critical.
		severity, title = severityWarning, "DNS check failing"
	case "packet-loss":
		severity, title = severityWarning, "High connection failure rate"
	case "latency":
		severity, title = severityWarning, "Slow internet connect time"
	}
	return []Candidate{{
		Kind:      KindNetworkDegraded,
		Severity:  severity,
		Title:     title,
		Message:   last.Message,
		DedupeKey: s.Source + ":network:" + issue,
		Data:      map[string]any{"issue": issue},
	}}, true
}

func deviceRule(s Snapshot) []Candidate {
	candidates := make([]Candidate, 0, len(s.NewDevices))
	for _, device := range s.NewDevices {
		candidates = append(candidates, Candidate{
			Kind:      KindDeviceNew,
			Severity:  severityInfo,
			Title:     "New device detected",
			Message:   device.Name + " joined the network for the first time.",
			DedupeKey: fmt.Sprintf("%s%d", deviceKeyPrefix(s.Source), device.ID),
			Data:      map[string]any{"deviceId": device.ID, "occurredAt": device.FirstSeenAt.UTC()},
		})
	}
	return candidates
}

func eventRulesFor(s Snapshot) []Candidate {
	candidates := make([]Candidate, 0, len(s.Events))
	for _, event := range s.Events {
		rule, ok := eventRules[event.EventType]
		if !ok {
			continue
		}
		message := strings.TrimSpace(event.Message)
		if message == "" {
			message = rule.fallback
		}
		candidates = append(candidates, Candidate{
			Kind:                rule.kind,
			Severity:            rule.severity,
			Title:               rule.title,
			Message:             message,
			DedupeKey:           fmt.Sprintf("%s%d", eventKeyPrefix(s.Source), event.ID),
			MaintenanceWindowID: event.MaintenanceWindowID,
			Data:                map[string]any{"eventId": event.ID, "occurredAt": event.OccurredAt.UTC()},
		})
	}
	return candidates
}

func deviceKeyPrefix(source string) string { return source + ":device:" }

func eventKeyPrefix(source string) string { return source + ":event:" }
