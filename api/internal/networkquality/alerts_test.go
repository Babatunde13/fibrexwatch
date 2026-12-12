package networkquality

import (
	"strings"
	"testing"
)

var (
	fastMS = 20
	slowMS = 250

	healthy      = Reading{GatewayReachable: true, InternetReachable: true, DNSReachable: true, InternetLatencyMS: &fastMS}
	gatewayDown  = Reading{}
	internetDown = Reading{GatewayReachable: true}
	dnsDown      = Reading{GatewayReachable: true, InternetReachable: true}
	lossy        = Reading{GatewayReachable: true, InternetReachable: true, DNSReachable: true, InternetLatencyMS: &fastMS, InternetLossPercent: 66}
	slow         = Reading{GatewayReachable: true, InternetReachable: true, DNSReachable: true, InternetLatencyMS: &slowMS}
)

// observeAll feeds readings and returns the event types in order.
func observeAll(tracker *Tracker, readings ...Reading) []string {
	var types []string
	for _, reading := range readings {
		for _, event := range tracker.Observe(reading) {
			types = append(types, event.Type)
		}
	}
	return types
}

func TestTrackerRaisesAfterConsecutiveBadSamples(t *testing.T) {
	tests := []struct {
		name    string
		reading Reading
		want    string
	}{
		{"gateway", gatewayDown, "gateway_unreachable"},
		{"internet", internetDown, "internet_unreachable"},
		{"dns", dnsDown, "dns_resolution_failed"},
		{"failure rate", lossy, "internet_packet_loss"},
		{"connect time", slow, "internet_latency_high"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			tracker := &Tracker{}
			for sample := 1; sample < RaiseAfter; sample++ {
				if events := tracker.Observe(test.reading); len(events) != 0 {
					t.Fatalf("sample %d raised %+v before %d bad samples", sample, events, RaiseAfter)
				}
			}
			events := tracker.Observe(test.reading)
			if len(events) != 1 || events[0].Type != test.want || events[0].Message == "" {
				t.Fatalf("events = %+v, want one %s", events, test.want)
			}
			if got := observeAll(tracker, test.reading, test.reading); len(got) != 0 {
				t.Fatalf("repeated issue produced %v, want none", got)
			}
		})
	}
}

func TestTrackerHealthyProducesNoEvents(t *testing.T) {
	if got := observeAll(&Tracker{}, healthy, healthy, healthy, healthy); len(got) != 0 {
		t.Fatalf("events = %v, want none", got)
	}
}

func TestTrackerClearsAfterConsecutiveGoodSamples(t *testing.T) {
	tracker := &Tracker{}
	observeAll(tracker, gatewayDown, gatewayDown, gatewayDown)
	if got := observeAll(tracker, healthy); len(got) != 0 {
		t.Fatalf("one good sample cleared the issue: %v", got)
	}
	got := observeAll(tracker, healthy)
	if len(got) != 1 || got[0] != "network_quality_recovered" {
		t.Fatalf("events = %v, want recovery after %d good samples", got, ClearAfter)
	}
	if tracker.Confirmed() != "" {
		t.Fatalf("confirmed = %q, want healthy", tracker.Confirmed())
	}
}

func TestTrackerFlappingDoesNotStorm(t *testing.T) {
	// Alternating samples while healthy never form a bad streak.
	tracker := &Tracker{}
	var flapping []Reading
	for range 20 {
		flapping = append(flapping, internetDown, healthy)
	}
	if got := observeAll(tracker, flapping...); len(got) != 0 {
		t.Fatalf("flapping while healthy produced %v, want none", got)
	}

	// Once an issue is confirmed, alternating samples never form a good streak.
	observeAll(tracker, internetDown, internetDown, internetDown)
	if got := observeAll(tracker, flapping...); len(got) != 0 {
		t.Fatalf("flapping while down produced %v, want none", got)
	}
}

func TestTrackerMixedBadSamplesStillRaise(t *testing.T) {
	got := observeAll(&Tracker{}, internetDown, dnsDown, internetDown)
	if len(got) != 1 || got[0] != "internet_unreachable" {
		t.Fatalf("events = %v, want the latest issue after %d bad samples", got, RaiseAfter)
	}
}

func TestTrackerSwitchesIssueOnlyWhenNewIssueIsStable(t *testing.T) {
	tracker := &Tracker{}
	observeAll(tracker, internetDown, internetDown, internetDown)
	if got := observeAll(tracker, gatewayDown, gatewayDown, internetDown); len(got) != 0 {
		t.Fatalf("unstable switch produced %v, want none", got)
	}
	got := observeAll(tracker, gatewayDown, gatewayDown, gatewayDown)
	if len(got) != 1 || got[0] != "gateway_unreachable" {
		t.Fatalf("events = %v, want gateway_unreachable", got)
	}
}

func TestNewTrackerReplaysHistoryWithoutEvents(t *testing.T) {
	tracker := NewTracker([]Reading{healthy, dnsDown, dnsDown, dnsDown})
	if tracker.Confirmed() != "dns" {
		t.Fatalf("confirmed = %q, want dns", tracker.Confirmed())
	}
	if got := observeAll(tracker, dnsDown); len(got) != 0 {
		t.Fatalf("restart repeated the alert: %v", got)
	}

	// A streak in progress before a restart continues.
	tracker = NewTracker([]Reading{healthy, gatewayDown, gatewayDown})
	if got := observeAll(tracker, gatewayDown); len(got) != 1 {
		t.Fatalf("events = %v, want the streak to complete", got)
	}
}

func TestEventMessagesDescribeTCPConnects(t *testing.T) {
	for _, reading := range []Reading{lossy, slow} {
		event := eventForIssue(issue(reading), reading)
		if !strings.Contains(event.Message, "TCP") {
			t.Fatalf("message %q should say it measures TCP connects", event.Message)
		}
	}
}
