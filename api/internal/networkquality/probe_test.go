package networkquality

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
)

// fakeDialer answers TCP connects from a table without touching the network.
type fakeDialer struct {
	mu    sync.Mutex
	down  map[string]bool
	calls map[string]int
}

func newFakeDialer(down ...string) *fakeDialer {
	dialer := &fakeDialer{down: map[string]bool{}, calls: map[string]int{}}
	for _, target := range down {
		dialer.down[target] = true
	}
	return dialer
}

func (d *fakeDialer) dial(_ context.Context, _, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls[address]++
	d.mu.Unlock()
	if d.down[address] {
		return nil, errors.New("connection refused")
	}
	client, server := net.Pipe()
	_ = server.Close()
	return client, nil
}

func testProber(dialer *fakeDialer, lookup lookupFunc) *Prober {
	prober := New("gateway.test:80", []string{"a.test:443", "b.test:443", "c.test:443"}, "")
	prober.dialContext = dialer.dial
	if lookup == nil {
		lookup = func(context.Context, string) error { return nil }
	}
	prober.lookup = lookup
	return prober
}

func TestProbeTargetMeasuresReachableTarget(t *testing.T) {
	result := testProber(newFakeDialer(), nil).probeTarget(context.Background(), "safe.test:443", 3)
	if result.latency == nil || *result.latency < 1 {
		t.Fatalf("latency = %v, want a positive measurement", result.latency)
	}
	if result.failurePercent() != 0 {
		t.Fatalf("failure rate = %d, want 0", result.failurePercent())
	}
}

func TestProbeTargetTreatsMissingTargetAsFullFailure(t *testing.T) {
	result := testProber(newFakeDialer(), nil).probeTarget(context.Background(), "", 3)
	if result.latency != nil || result.failurePercent() != 100 {
		t.Fatalf("latency = %v, failure = %d; want nil, 100", result.latency, result.failurePercent())
	}
}

func TestProbeWithoutGatewayTargetIsNotAnOutage(t *testing.T) {
	prober := testProber(newFakeDialer(), nil)
	prober.gatewayTarget = ""
	reading := prober.Probe(context.Background())
	if !reading.GatewayReachable || reading.GatewayLatencyMS != nil || reading.GatewayLossPercent != 0 {
		t.Fatalf("reading = %+v, want the gateway not measured", reading)
	}
	if got := observeAll(&Tracker{}, reading, reading, reading); len(got) != 0 {
		t.Fatalf("events = %v, want none", got)
	}

	// A configured gateway that refuses connections is still a failure.
	reading = testProber(newFakeDialer("gateway.test:80"), nil).Probe(context.Background())
	if reading.GatewayReachable || reading.GatewayLossPercent != 100 {
		t.Fatalf("reading = %+v, want the gateway down", reading)
	}
}

func TestProbeInternetQuorum(t *testing.T) {
	tests := []struct {
		name          string
		down          []string
		wantReachable bool
		wantFailure   int
	}{
		{"all answer", nil, true, 0},
		{"one provider down", []string{"a.test:443"}, true, 33},
		{"two providers down", []string{"a.test:443", "b.test:443"}, true, 66},
		{"all down", []string{"a.test:443", "b.test:443", "c.test:443"}, false, 100},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dialer := newFakeDialer(test.down...)
			reading := testProber(dialer, nil).Probe(context.Background())
			if reading.InternetReachable != test.wantReachable {
				t.Fatalf("reachable = %v, want %v", reading.InternetReachable, test.wantReachable)
			}
			if reading.InternetLossPercent != test.wantFailure {
				t.Fatalf("failure rate = %d, want %d", reading.InternetLossPercent, test.wantFailure)
			}
			if (reading.InternetLatencyMS != nil) != test.wantReachable {
				t.Fatalf("latency = %v with reachable %v", reading.InternetLatencyMS, test.wantReachable)
			}
			for _, target := range []string{"a.test:443", "b.test:443", "c.test:443"} {
				if dialer.calls[target] != attemptsPerTarget {
					t.Fatalf("%s dialled %d times, want %d", target, dialer.calls[target], attemptsPerTarget)
				}
			}
		})
	}
}

func TestCombineTargetsUsesMedianOfAnsweringTargets(t *testing.T) {
	ms := func(value int) *int { return &value }
	combined := combineTargets([]targetResult{
		{latency: ms(15), attempts: 2, successes: 2},
		{latency: ms(400), attempts: 2, successes: 1},
		{latency: ms(30), attempts: 2, successes: 2},
		{attempts: 2},
	})
	if combined.latency == nil || *combined.latency != 30 {
		t.Fatalf("latency = %v, want median 30 ms", combined.latency)
	}
	if combined.failurePercent() != 37 {
		t.Fatalf("failure rate = %d, want 37 (3 of 8 failed)", combined.failurePercent())
	}
}

func TestMedian(t *testing.T) {
	tests := []struct {
		values []int
		want   *int
	}{
		{nil, nil},
		{[]int{7}, intPointer(7)},
		{[]int{9, 1, 5}, intPointer(5)},
		{[]int{40, 10, 20, 30}, intPointer(25)},
	}
	for _, test := range tests {
		got := median(test.values)
		if (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
			t.Fatalf("median(%v) = %v, want %v", test.values, got, test.want)
		}
	}
}

func TestProbeDNSUsesCacheBustingNameAndAcceptsNXDOMAIN(t *testing.T) {
	var hosts []string
	lookup := func(_ context.Context, host string) error {
		hosts = append(hosts, host)
		return &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	prober := testProber(newFakeDialer(), lookup)
	first := prober.probeDNS(context.Background())
	second := prober.probeDNS(context.Background())
	if first == nil || second == nil {
		t.Fatalf("NXDOMAIN should count as an answered query")
	}
	if len(hosts) != 2 || hosts[0] == hosts[1] {
		t.Fatalf("hosts = %v, want two different names", hosts)
	}
	if !strings.HasSuffix(hosts[0], "."+dnsProbeZone) {
		t.Fatalf("host %q should be a fully qualified name under %s", hosts[0], dnsProbeZone)
	}
}

func TestProbeDNSFailsOnTimeoutOrServerError(t *testing.T) {
	for _, err := range []error{
		&net.DNSError{Err: "i/o timeout", IsTimeout: true},
		&net.DNSError{Err: "server misbehaving", IsTemporary: true},
		errors.New("network unreachable"),
	} {
		lookup := func(context.Context, string) error { return err }
		if latency := testProber(newFakeDialer(), lookup).probeDNS(context.Background()); latency != nil {
			t.Fatalf("error %v: latency = %d, want failure", err, *latency)
		}
	}
}

func intPointer(value int) *int { return &value }
