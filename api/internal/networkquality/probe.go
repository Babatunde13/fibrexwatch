// Package networkquality measures reachability from the collector host with
// bounded TCP connects and a direct DNS query.
//
// The numbers are TCP connect times and connection failure rates seen from the
// collector host, not ICMP latency or packet loss. They include the collector's
// own link, so a collector on Wi-Fi reports Wi-Fi problems as well.
package networkquality

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	// DefaultDNSServer is queried directly so the OS resolver cache is bypassed.
	DefaultDNSServer = "1.1.1.1:53"
	// dnsProbeZone is IANA-reserved and stable. A random label under it is never
	// cached, so the resolver has to answer (with NXDOMAIN) on every check.
	dnsProbeZone = "example.com."

	gatewayAttempts   = 3
	attemptsPerTarget = 2
	probeTimeout      = 1500 * time.Millisecond
	// MaxInternetTargets bounds how many targets are probed in parallel.
	MaxInternetTargets = 8

	cacheBustingLabelSize = 8
)

// DefaultInternetTargets are independent anycast networks, so an outage at one
// provider does not look like a full internet outage.
var DefaultInternetTargets = []string{"1.1.1.1:443", "8.8.8.8:443", "9.9.9.9:443"}

// Reading is one network-quality sample. Field names keep their original
// storage names: the "latency" fields hold TCP connect times and the "loss"
// fields hold connection failure rates.
type Reading struct {
	RecordedAt time.Time
	// GatewayReachable reports whether the router's web server accepted a TCP connection.
	// It is also true, with a nil GatewayLatencyMS, when no gateway target is configured:
	// a check that never ran must not count as an outage.
	GatewayReachable bool
	// GatewayLatencyMS is the median TCP connect time to the router's web port.
	GatewayLatencyMS *int
	// GatewayLossPercent is the share of failed TCP connects to the router's web port.
	GatewayLossPercent int
	// InternetReachable is false only when every internet target failed.
	InternetReachable bool
	// InternetLatencyMS is the median, across answering targets, of each target's
	// median TCP connect time.
	InternetLatencyMS *int
	// InternetLossPercent is the share of failed TCP connects across all targets.
	InternetLossPercent int
	DNSReachable        bool
	DNSLatencyMS        *int
}

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// lookupFunc resolves host and returns the resolver error, if any.
type lookupFunc func(ctx context.Context, host string) error

// Prober runs one bounded set of checks per Probe call.
type Prober struct {
	gatewayTarget   string
	internetTargets []string
	dialContext     dialFunc
	lookup          lookupFunc
}

// New returns a Prober. An empty gatewayTarget skips the gateway check. An empty internetTargets uses DefaultInternetTargets and
// an empty dnsServer uses DefaultDNSServer.
func New(gatewayTarget string, internetTargets []string, dnsServer string) *Prober {
	if len(internetTargets) == 0 {
		internetTargets = DefaultInternetTargets
	}
	if dnsServer == "" {
		dnsServer = DefaultDNSServer
	}
	dialer := &net.Dialer{}
	return &Prober{
		gatewayTarget:   gatewayTarget,
		internetTargets: slices.Clone(internetTargets),
		dialContext:     dialer.DialContext,
		lookup:          directLookup(dialer, dnsServer),
	}
}

// directLookup queries dnsServer with Go's resolver instead of the OS resolver,
// whose cache (e.g. mDNSResponder) would otherwise answer most checks.
func directLookup(dialer *net.Dialer, dnsServer string) lookupFunc {
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dnsServer)
		},
	}
	return func(ctx context.Context, host string) error {
		_, err := resolver.LookupHost(ctx, host)
		return err
	}
}

// Probe measures the gateway, the internet targets and DNS. It never returns an
// error: failures are part of the reading.
func (p *Prober) Probe(ctx context.Context) Reading {
	var gateway targetResult
	gatewayReachable, gatewayLoss := true, 0
	if p.gatewayTarget != "" {
		gateway = p.probeTarget(ctx, p.gatewayTarget, gatewayAttempts)
		gatewayReachable, gatewayLoss = gateway.latency != nil, gateway.failurePercent()
	}
	internet := p.probeInternet(ctx)
	dnsLatency := p.probeDNS(ctx)
	return Reading{
		RecordedAt:          time.Now(),
		GatewayReachable:    gatewayReachable,
		GatewayLatencyMS:    gateway.latency,
		GatewayLossPercent:  gatewayLoss,
		InternetReachable:   internet.latency != nil,
		InternetLatencyMS:   internet.latency,
		InternetLossPercent: internet.failurePercent(),
		DNSReachable:        dnsLatency != nil,
		DNSLatencyMS:        dnsLatency,
	}
}

// targetResult summarises the TCP connects to one or more targets.
type targetResult struct {
	latency   *int
	attempts  int
	successes int
}

func (r targetResult) failurePercent() int {
	if r.attempts == 0 {
		return 100
	}
	return (r.attempts - r.successes) * 100 / r.attempts
}

// probeTarget makes sequential TCP connects to target and reports the median
// connect time of the successful ones.
func (p *Prober) probeTarget(ctx context.Context, target string, attempts int) targetResult {
	result := targetResult{attempts: attempts}
	if target == "" {
		return result
	}
	durations := make([]int, 0, attempts)
	for range attempts {
		attemptContext, cancel := context.WithTimeout(ctx, probeTimeout)
		started := time.Now()
		connection, err := p.dialContext(attemptContext, "tcp", target)
		elapsed := time.Since(started)
		cancel()
		if err != nil {
			continue
		}
		_ = connection.Close()
		durations = append(durations, max(1, int(elapsed.Milliseconds())))
	}
	result.successes = len(durations)
	result.latency = median(durations)
	return result
}

// probeInternet probes every internet target in parallel and combines them with
// combineTargets. Configuration limits the list to MaxInternetTargets.
func (p *Prober) probeInternet(ctx context.Context) targetResult {
	results := make([]targetResult, len(p.internetTargets))
	var wg sync.WaitGroup
	for index, target := range p.internetTargets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[index] = p.probeTarget(ctx, target, attemptsPerTarget)
		}()
	}
	wg.Wait()
	return combineTargets(results)
}

// combineTargets applies the quorum rule: the internet counts as down only when
// no target answered, so one provider's outage only raises the failure rate.
// The latency is the median of the answering targets' latencies.
func combineTargets(results []targetResult) targetResult {
	var combined targetResult
	latencies := make([]int, 0, len(results))
	for _, result := range results {
		combined.attempts += result.attempts
		combined.successes += result.successes
		if result.latency != nil {
			latencies = append(latencies, *result.latency)
		}
	}
	combined.latency = median(latencies)
	return combined
}

// probeDNS times a lookup of a random, uncached name on the fixed resolver. An
// NXDOMAIN answer is the expected result and counts as success; timeouts and
// server failures do not.
func (p *Prober) probeDNS(ctx context.Context) *int {
	attemptContext, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	host, err := cacheBustingName()
	if err != nil {
		return nil
	}
	started := time.Now()
	if err := p.lookup(attemptContext, host); err != nil && !isNotFound(err) {
		return nil
	}
	latency := max(1, int(time.Since(started).Milliseconds()))
	return &latency
}

func isNotFound(err error) bool {
	var dnsError *net.DNSError
	return errors.As(err, &dnsError) && dnsError.IsNotFound && !dnsError.IsTimeout
}

func cacheBustingName() (string, error) {
	label := make([]byte, cacheBustingLabelSize)
	if _, err := rand.Read(label); err != nil {
		return "", err
	}
	return "fxw-" + hex.EncodeToString(label) + "." + dnsProbeZone, nil
}

// median returns the median of values (the rounded-down mean of the two middle
// values for an even count), or nil when values is empty.
func median(values []int) *int {
	if len(values) == 0 {
		return nil
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	middle := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		middle = (sorted[len(sorted)/2-1] + middle) / 2
	}
	return &middle
}
