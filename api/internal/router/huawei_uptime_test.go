package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseHuaweiUptime(t *testing.T) {
	tests := []struct {
		name     string
		document string
		want     uint64
		ok       bool
	}{
		{"var seconds", `var SysUpTime = '86400';`, 86400, true},
		{"bare number", `var uptime=3600;`, 3600, true},
		{"object property", `var stDeviceInfo = {SerialNumber: "x", UpTime: "7265"};`, 7265, true},
		{"quoted property", `{"upTime": "120"}`, 120, true},
		{"long units", `var UpTime = '1 day 2 hours 3 minutes 4 seconds';`, 93784, true},
		{"plural days", `var UpTime = "3 days, 5 hours and 1 minute";`, 277260, true},
		{"short units", `var UpTime = '2d 3h 4m 5s';`, 183845, true},
		{"abbreviations", `var UpTime = '4 hrs 30 mins 10 secs';`, 16210, true},
		{"clock with days", `var UpTime = '2 days, 03:04:05';`, 183845, true},
		{"clock only", `var UpTime = '03:04:05';`, 11045, true},
		{"hex escaped", `var UpTime = '1\x20day\x202\x20hours';`, 93600, true},
		{
			"html table row",
			`<tr><td class="label">System Uptime:</td><td class="value"> 1 day 2 hours </td></tr>`,
			93600, true,
		},
		{"label skipped then value", "var UptimeText = 'Uptime';\nvar SysUpTime = '60';", 60, true},
		{"wan uptime ignored", `var WanUpTime = '500';`, 0, false},
		{"ppp uptime ignored", `var PPPUpTime = '500'; var SysUpTime = '900';`, 900, true},
		{"setup time ignored", `var SetupTime = '500';`, 0, false},
		{"zero is unknown", `var UpTime = '0';`, 0, false},
		{"unknown text", `var UpTime = '3 h (approx)';`, 0, false},
		{"absurd value", `var UpTime = '99999999999';`, 0, false},
		{"comparison not assignment", `if (UpTime == '5') {}`, 0, false},
		{"missing", `var SerialNumber = 'x';`, 0, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := parseHuaweiUptime(test.document)
			if got != test.want || ok != test.ok {
				t.Fatalf("parseHuaweiUptime = %d, %t; want %d, %t", got, ok, test.want, test.ok)
			}
		})
	}
}

// TestHuaweiUptimeMakesRebootAReset checks the end-to-end intent of BUG-12: a
// reboot whose counters look like a plausible 32-bit wrap is booked as a reset
// once both readings carry a parsed uptime.
func TestHuaweiUptimeMakesRebootAReset(t *testing.T) {
	before, _ := parseHuaweiUptime(`var SysUpTime = '1 day';`)
	after, _ := parseHuaweiUptime(`var SysUpTime = '45';`)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	previous := TrafficCounters{
		RecordedAt: at, DownloadBytes: 4_294_000_000, UploadBytes: 4_294_000_000, UptimeSeconds: before,
	}
	current := TrafficCounters{
		RecordedAt: at.Add(time.Minute), DownloadBytes: 1_000, UploadBytes: 1_000, UptimeSeconds: after,
	}

	delta := CalculateDelta(previous, current, DefaultMaxBytesPerSecond)
	if !delta.Reset || delta.Wrapped || delta.DownloadBytes != 1_000 {
		t.Fatalf("with uptime: %#v, want a reset of 1000 bytes", delta)
	}
	previous.UptimeSeconds, current.UptimeSeconds = 0, 0
	if delta := CalculateDelta(previous, current, DefaultMaxBytesPerSecond); !delta.Wrapped {
		t.Fatalf("without uptime: %#v, want the wrap heuristic", delta)
	}
}

func newUptimeTestAdapter(t *testing.T, deviceInfo func() (int, string)) (*HuaweiAdapter, *fakeClock, *int) {
	t.Helper()
	adapter, clock := newPacedTestAdapter(t, nil)
	adapter.authenticated = true
	var deviceInfoCalls int
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := ""
		switch r.URL.Path {
		case huaweiWANInfoPath, huaweiWANListInfoPath, huaweiWANStatsPaths[1]:
		case huaweiWANStatsPaths[0]:
			body = `new WaninfoStats("wan.1", "250", "1000", "4", "10")`
		case huaweiDeviceInfoPath:
			deviceInfoCalls++
			status, body = deviceInfo()
		default:
			status = http.StatusNotFound
		}
		return &http.Response{
			StatusCode: status, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(body)), Request: r,
		}, nil
	})
	return adapter, clock, &deviceInfoCalls
}

func TestHuaweiConnectionCountersReadsUptime(t *testing.T) {
	adapter, _, calls := newUptimeTestAdapter(t, func() (int, string) {
		return http.StatusOK, `var SysUpTime = '3600';`
	})
	for i := 0; i < 2; i++ {
		counters, err := adapter.ConnectionCounters(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if counters.UptimeSeconds != 3600 || counters.DownloadBytes != 1000 {
			t.Fatalf("unexpected counters: %#v", counters)
		}
	}
	if *calls != 2 {
		t.Fatalf("device-info calls = %d, want one per poll", *calls)
	}
}

func TestHuaweiConnectionCountersToleratesMissingUptime(t *testing.T) {
	status := http.StatusNotFound
	adapter, clock, calls := newUptimeTestAdapter(t, func() (int, string) {
		if status != http.StatusOK {
			return status, ""
		}
		return status, `var SysUpTime = '60';`
	})

	counters, err := adapter.ConnectionCounters(context.Background())
	if err != nil {
		t.Fatalf("missing uptime must not fail the WAN reading: %v", err)
	}
	if counters.UptimeSeconds != 0 || counters.DownloadBytes != 1000 {
		t.Fatalf("unexpected counters: %#v", counters)
	}

	// Within the back-off the page is not requested again.
	status = http.StatusOK
	clock.Advance(huaweiUptimeRetryAfter - time.Second)
	if counters, err = adapter.ConnectionCounters(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counters.UptimeSeconds != 0 || *calls != 1 {
		t.Fatalf("uptime=%d calls=%d, want 0 and 1 during back-off", counters.UptimeSeconds, *calls)
	}

	clock.Advance(time.Second)
	if counters, err = adapter.ConnectionCounters(context.Background()); err != nil {
		t.Fatal(err)
	}
	if counters.UptimeSeconds != 60 || *calls != 2 {
		t.Fatalf("uptime=%d calls=%d, want 60 and 2 after back-off", counters.UptimeSeconds, *calls)
	}
}

func TestHuaweiConnectionCountersIgnoresForbiddenUptimePage(t *testing.T) {
	adapter, _, _ := newUptimeTestAdapter(t, func() (int, string) {
		return http.StatusForbidden, ""
	})
	counters, err := adapter.ConnectionCounters(context.Background())
	if err != nil {
		t.Fatalf("a forbidden uptime page must not fail or renew the session: %v", err)
	}
	if counters.UptimeSeconds != 0 {
		t.Fatalf("uptime = %d, want 0", counters.UptimeSeconds)
	}
}

func TestPlausibleUptime(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name              string
		previous, current uint64
		elapsed           time.Duration
		want              bool
	}{
		{"first read", 0, 500, 0, true},
		{"increase", 3600, 3660, time.Minute, true},
		{"reboot within interval", 86400, 45, time.Minute, true},
		{"reboot within slack", 86400, 150, time.Minute, true},
		{"drop larger than elapsed", 86400, 7200, time.Minute, false},
		{"drop after a long gap", 86400, 7200, 3 * time.Hour, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := plausibleUptime(test.previous, at, test.current, at.Add(test.elapsed))
			if got != test.want {
				t.Fatalf("plausibleUptime = %t, want %t", got, test.want)
			}
		})
	}
}

func TestHuaweiConnectionCountersIgnoresImplausibleUptimeDrop(t *testing.T) {
	uptime := "86400"
	adapter, clock, _ := newUptimeTestAdapter(t, func() (int, string) {
		return http.StatusOK, `var SysUpTime = '` + uptime + `';`
	})
	if counters, err := adapter.ConnectionCounters(context.Background()); err != nil ||
		counters.UptimeSeconds != 86400 {
		t.Fatalf("first read: %#v, %v", counters, err)
	}
	clock.Advance(time.Minute)
	uptime = "7200"
	counters, err := adapter.ConnectionCounters(context.Background())
	if err != nil || counters.UptimeSeconds != 0 {
		t.Fatalf("implausible drop: %#v, %v; want unknown uptime", counters, err)
	}
	clock.Advance(time.Minute)
	uptime = "7260"
	if counters, err = adapter.ConnectionCounters(context.Background()); err != nil ||
		counters.UptimeSeconds != 7260 {
		t.Fatalf("after drop: %#v, %v; want the uptime trusted again", counters, err)
	}
	clock.Advance(time.Minute)
	uptime = "30"
	if counters, err = adapter.ConnectionCounters(context.Background()); err != nil ||
		counters.UptimeSeconds != 30 {
		t.Fatalf("real reboot: %#v, %v; want 30", counters, err)
	}
}
