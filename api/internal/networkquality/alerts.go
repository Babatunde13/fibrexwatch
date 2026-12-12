package networkquality

import "fmt"

const (
	highInternetLatencyMS = 200
	highFailurePercent    = 50

	// RaiseAfter is the number of consecutive bad samples needed to raise an
	// issue, and to switch from one confirmed issue to another.
	RaiseAfter = 3
	// ClearAfter is the number of consecutive good samples needed to clear a
	// confirmed issue.
	ClearAfter = 2
)

// Event is a collector event to record when the confirmed state changes.
type Event struct {
	Type    string
	Message string
}

// Tracker turns individual readings into debounced events. One bad sample does
// not raise an issue and one good sample does not clear it, so a flapping link
// produces at most one event per confirmed change instead of one per sample.
// A Tracker is not safe for concurrent use.
type Tracker struct {
	confirmed      string
	badStreak      int
	goodStreak     int
	candidate      string
	candidateCount int
}

// NewTracker replays history (oldest first) without emitting events, so the
// confirmed state survives worker restarts and one-shot runs.
func NewTracker(history []Reading) *Tracker {
	tracker := &Tracker{}
	for _, reading := range history {
		tracker.Observe(reading)
	}
	return tracker
}

// Observe feeds one reading and returns the events for any confirmed change.
func (t *Tracker) Observe(reading Reading) []Event {
	current := issue(reading)
	if current == "" {
		t.badStreak = 0
		t.goodStreak++
		t.candidate, t.candidateCount = "", 0
		if t.confirmed == "" || t.goodStreak < ClearAfter {
			return nil
		}
		t.confirmed = ""
		return []Event{{
			Type:    "network_quality_recovered",
			Message: "Router, internet, and DNS connection checks returned to normal.",
		}}
	}

	t.goodStreak = 0
	t.badStreak++
	if t.confirmed == "" {
		if t.badStreak < RaiseAfter {
			return nil
		}
		// The issue kind may vary inside a bad streak; report the latest one.
		t.confirmed = current
		return []Event{eventForIssue(current, reading)}
	}
	if current == t.confirmed {
		t.candidate, t.candidateCount = "", 0
		return nil
	}
	if current == t.candidate {
		t.candidateCount++
	} else {
		t.candidate, t.candidateCount = current, 1
	}
	if t.candidateCount < RaiseAfter {
		return nil
	}
	t.confirmed = current
	t.candidate, t.candidateCount = "", 0
	return []Event{eventForIssue(current, reading)}
}

// Confirmed returns the confirmed issue kind, or "" when healthy.
func (t *Tracker) Confirmed() string {
	return t.confirmed
}

func issue(reading Reading) string {
	if !reading.GatewayReachable {
		return "gateway"
	}
	if !reading.InternetReachable {
		return "internet"
	}
	if !reading.DNSReachable {
		return "dns"
	}
	if reading.InternetLossPercent >= highFailurePercent {
		return "packet-loss"
	}
	if reading.InternetLatencyMS != nil && *reading.InternetLatencyMS >= highInternetLatencyMS {
		return "latency"
	}
	return ""
}

// eventForIssue keeps the original event types, which other parts of the app
// match on; only the messages describe what is actually measured.
func eventForIssue(issue string, reading Reading) Event {
	switch issue {
	case "gateway":
		return Event{
			Type: "gateway_unreachable",
			Message: fmt.Sprintf("The router's web server refused or timed out on every TCP "+
				"connection from the collector for %d checks in a row; the problem is likely "+
				"inside the local network or on the collector's own link.", RaiseAfter),
		}
	case "internet":
		prefix := "None"
		if reading.GatewayLatencyMS != nil {
			prefix = "The router responded, but none"
		}
		return Event{
			Type: "internet_unreachable",
			Message: fmt.Sprintf("%s of the internet check targets accepted a TCP connection "+
				"for %d checks in a row; the upstream connection may be unavailable.",
				prefix, RaiseAfter),
		}
	case "dns":
		return Event{
			Type: "dns_resolution_failed",
			Message: fmt.Sprintf("Internet targets accepted connections, but the check DNS "+
				"resolver did not answer for %d checks in a row. If this network blocks direct "+
				"DNS, set NETWORK_QUALITY_DNS_SERVER to a resolver it allows.", RaiseAfter),
		}
	case "packet-loss":
		return Event{
			Type: "internet_packet_loss",
			Message: fmt.Sprintf("%d%% of TCP connection attempts to the internet check "+
				"targets failed (alert threshold %d%%, %d checks in a row).",
				reading.InternetLossPercent, highFailurePercent, RaiseAfter),
		}
	case "latency":
		return Event{
			Type: "internet_latency_high",
			Message: fmt.Sprintf("Median TCP connect time to the internet check targets "+
				"reached %d ms, above the %d ms alert threshold (%d checks in a row).",
				*reading.InternetLatencyMS, highInternetLatencyMS, RaiseAfter),
		}
	default:
		return Event{}
	}
}
