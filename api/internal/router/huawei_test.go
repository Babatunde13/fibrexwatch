package router

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestParseHuaweiProductName(t *testing.T) {
	got, err := parseHuaweiProductName(`<script>var ProductName = 'HG8145X7\x2d10';</script>`)
	if err != nil {
		t.Fatal(err)
	}
	if got != "HG8145X7-10" {
		t.Fatalf("model = %q, want HG8145X7-10", got)
	}
}

func TestHuaweiAuthenticate(t *testing.T) {
	var loginCalls int
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		switch r.URL.Path {
		case "/asp/GetRandCount.asp":
			body = "test-token"
		case "/login.cgi":
			loginCalls++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if got := r.Form.Get("UserName"); got != "admin" {
				t.Errorf("username = %q", got)
			}
			if got := r.Form.Get("PassWord"); got != base64.StdEncoding.EncodeToString([]byte("secret")) {
				t.Errorf("encoded password = %q", got)
			}
			if got := r.Form.Get("x.X_HW_Token"); got != "test-token" {
				t.Errorf("token = %q", got)
			}
			body = ""
		case "/index.asp":
			cookie, err := r.Cookie("Cookie")
			if err != nil || cookie.Value != "body:Language:english:id=-1" {
				t.Errorf("language/session cookie was not retained: cookie=%v error=%v", cookie, err)
			}
			body = `<script src="/js/main.js"></script>`
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if loginCalls != 1 {
		t.Fatalf("login calls = %d, want 1", loginCalls)
	}
	if adapter.landingPath != "/index.asp" {
		t.Fatalf("landing path = %q", adapter.landingPath)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestHuaweiAuthenticateRequiresCredentials(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://192.0.2.1", false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Authenticate(context.Background()); err != ErrCredentialsRequired {
		t.Fatalf("error = %v, want ErrCredentialsRequired", err)
	}
}

// fakeClock is a manually advanced clock for login pacing tests.
type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newPacedTestAdapter(t *testing.T, transport roundTripFunc) (*HuaweiAdapter, *fakeClock) {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret", WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = transport
	return adapter, clock
}

func assertLoginDeferred(t *testing.T, err error, wantRetryAt time.Time) {
	t.Helper()
	var deferred *LoginDeferredError
	if !errors.As(err, &deferred) || !errors.Is(err, ErrLoginDeferred) {
		t.Fatalf("error = %v, want LoginDeferredError", err)
	}
	if !deferred.RetryAt.Equal(wantRetryAt) {
		t.Fatalf("retry at = %v, want %v", deferred.RetryAt, wantRetryAt)
	}
}

func TestHuaweiAuthenticateRetriesTransientFailureAfterMinimumInterval(t *testing.T) {
	var tokenCalls int
	adapter, clock := newPacedTestAdapter(t, func(r *http.Request) (*http.Response, error) {
		body := ""
		switch r.URL.Path {
		case "/asp/GetRandCount.asp":
			tokenCalls++
			if tokenCalls == 1 {
				return nil, errors.New("network unavailable")
			}
			body = "test-token"
		case "/login.cgi":
		case "/index.asp":
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	start := clock.Now()

	if err := adapter.Authenticate(context.Background()); err == nil || errors.Is(err, ErrLoginDeferred) {
		t.Fatalf("error = %v, want transient authentication failure", err)
	}
	clock.Advance(huaweiMinLoginInterval - time.Second)
	assertLoginDeferred(t, adapter.Authenticate(context.Background()), start.Add(huaweiMinLoginInterval))
	if tokenCalls != 1 {
		t.Fatalf("token calls = %d within minimum interval, want 1", tokenCalls)
	}
	clock.Advance(time.Second)
	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatalf("retry authentication: %v", err)
	}
	if tokenCalls != 2 {
		t.Fatalf("token calls = %d, want 2", tokenCalls)
	}
}

func TestHuaweiReauthenticateRespectsMinimumInterval(t *testing.T) {
	var loginCalls int
	adapter, clock := newPacedTestAdapter(t, func(r *http.Request) (*http.Response, error) {
		body := "test-token"
		if r.URL.Path == "/login.cgi" {
			loginCalls++
			body = ""
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	start := clock.Now()

	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock.Advance(10 * time.Second)
	assertLoginDeferred(t, adapter.reauthenticate(context.Background()), start.Add(huaweiMinLoginInterval))
	if loginCalls != 1 {
		t.Fatalf("login calls = %d, want 1", loginCalls)
	}
	clock.Advance(huaweiMinLoginInterval)
	if err := adapter.reauthenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if loginCalls != 2 {
		t.Fatalf("login calls = %d, want 2", loginCalls)
	}
}

func TestHuaweiAuthenticateCoolsDownAfterRejection(t *testing.T) {
	var requestCalls int
	reject := true
	adapter, clock := newPacedTestAdapter(t, func(r *http.Request) (*http.Response, error) {
		requestCalls++
		body := "test-token"
		if r.URL.Path == "/login.cgi" {
			body = ""
			if reject {
				body = `LoginFailedFlag = '1'`
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	start := clock.Now()

	if err := adapter.Authenticate(context.Background()); !errors.Is(err, ErrAuthenticationFailed) {
		t.Fatalf("first error = %v, want ErrAuthenticationFailed", err)
	}
	firstRequestCount := requestCalls
	// Both the regular and the session-renewal path must honour the cooldown,
	// including after the minimum interval has passed.
	clock.Advance(5 * time.Minute)
	assertLoginDeferred(t, adapter.Authenticate(context.Background()), start.Add(huaweiLoginCooldown))
	assertLoginDeferred(t, adapter.reauthenticate(context.Background()), start.Add(huaweiLoginCooldown))
	clock.Advance(huaweiLoginCooldown - 5*time.Minute - time.Second)
	assertLoginDeferred(t, adapter.Authenticate(context.Background()), start.Add(huaweiLoginCooldown))
	if requestCalls != firstRequestCount {
		t.Fatalf("request calls = %d during cooldown, want %d", requestCalls, firstRequestCount)
	}

	clock.Advance(time.Second)
	reject = false
	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatalf("authentication after cooldown: %v", err)
	}
	if requestCalls == firstRequestCount {
		t.Fatal("authentication after cooldown did not contact the router")
	}
}

// A booting ONT can answer the login with an error status or a bounce to its
// login page without a rejection marker; that must not cost the full cooldown.
func TestHuaweiAuthenticateShortCooldownForAmbiguousFailure(t *testing.T) {
	booting := true
	adapter, clock := newPacedTestAdapter(t, func(r *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, "test-token"
		if r.URL.Path == "/login.cgi" {
			body = ""
			if booting {
				status = http.StatusServiceUnavailable
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	start := clock.Now()

	if err := adapter.Authenticate(context.Background()); !errors.Is(err, ErrAuthenticationFailed) {
		t.Fatalf("first error = %v, want ErrAuthenticationFailed", err)
	}
	clock.Advance(huaweiMinLoginInterval)
	assertLoginDeferred(t, adapter.Authenticate(context.Background()), start.Add(huaweiAmbiguousLoginCooldown))
	clock.Advance(huaweiAmbiguousLoginCooldown - huaweiMinLoginInterval)
	booting = false
	if err := adapter.Authenticate(context.Background()); err != nil {
		t.Fatalf("authentication after short cooldown: %v", err)
	}
}

func TestHuaweiConnectionCountersRenewsExpiredSession(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.authenticated = true
	var loginCalls, wanPageCalls int
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := ""
		switch r.URL.Path {
		case huaweiWANInfoPath:
			wanPageCalls++
			if wanPageCalls == 1 {
				status = http.StatusForbidden
			}
		case "/asp/GetRandCount.asp":
			body = "renew-token"
		case "/login.cgi":
			loginCalls++
		case "/index.asp", huaweiWANListInfoPath:
		case huaweiWANStatsPaths[0]:
			body = `new WaninfoStats("wan.1", "250", "1000", "4", "10")`
		case huaweiWANStatsPaths[1]:
		default:
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})

	counters, err := adapter.ConnectionCounters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if loginCalls != 1 || wanPageCalls != 2 {
		t.Fatalf("login calls=%d WAN page calls=%d, want 1 and 2", loginCalls, wanPageCalls)
	}
	if counters.DownloadBytes != 1000 || counters.UploadBytes != 250 {
		t.Fatalf("unexpected counters: %#v", counters)
	}
}

func TestHuaweiDiscoveryReturnsOnlyUniqueLocalPaths(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.authenticated = true
	adapter.landingPath = "/index.asp"
	adapter.landingBody = `<script src="/js/main.js?token=secret"></script><a href="/status/device.asp">Status</a><script src="/js/main.js"></script>`
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `var pages = ["html/status/wan.asp", "/html/status/wan.asp", "/html/status/devices.html"];`
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	discovery, err := adapter.Discovery(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if discovery.LandingPath != "/index.asp" {
		t.Fatalf("landing path = %q", discovery.LandingPath)
	}
	if len(discovery.AssetPaths) != 2 || discovery.AssetPaths[0] != "/js/main.js" || discovery.AssetPaths[1] != "/status/device.asp" {
		t.Fatalf("asset paths = %#v", discovery.AssetPaths)
	}
	if len(discovery.PagePaths) != 0 {
		t.Fatalf("unexpected page paths = %#v", discovery.PagePaths)
	}
}

func TestHuaweiDiscoveryExtractsMenuPages(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.authenticated = true
	adapter.landingPath = "/index.asp"
	adapter.landingBody = `<script src="/Cusjs/frame.asp"></script>`
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := `var pages = ["/html/status/wan.asp", "/html/status/wan.asp", "/html/status/devices.html"];`
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	discovery, err := adapter.Discovery(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.PagePaths) != 2 || discovery.PagePaths[0] != "/html/status/wan.asp" || discovery.PagePaths[1] != "/html/status/devices.html" {
		t.Fatalf("page paths = %#v", discovery.PagePaths)
	}
}

func TestFetchLoginTokenStripsUTF8BOM(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("\uFEFFabc123\n")),
			Request:    r,
		}, nil
	})
	token, err := adapter.fetchLoginToken(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if token != "abc123" {
		t.Fatalf("token = %q, want abc123", token)
	}
}

func TestHuaweiLoginFollowsIndirectPageName(t *testing.T) {
	if match := localPageName.FindStringSubmatch(`<script>var pageName = '/html/amp/common/mainframe.asp'; top.location.replace(pageName);</script>`); len(match) != 2 || match[1] != "/html/amp/common/mainframe.asp" {
		t.Fatalf("page name match = %#v", match)
	}
}

func TestRelevantIdentifiersDoesNotReturnValues(t *testing.T) {
	fields := relevantIdentifiers(`var BytesReceived = "123456"; var MACAddress = "aa:bb:cc:dd:ee:ff"; var Password = "secret";`)
	if len(fields) != 2 || fields[0] != "BytesReceived" || fields[1] != "MACAddress" {
		t.Fatalf("fields = %#v", fields)
	}
}

func TestRelevantStructuresReturnsSignaturesOnly(t *testing.T) {
	structures := relevantStructures(`function DeviceInfo(mac, ip, password) { this.mac = mac; } function IgnoreMe(foo) {}`)
	if len(structures) != 1 || structures[0] != "DeviceInfo(mac,ip,password)" {
		t.Fatalf("structures = %#v", structures)
	}
}

func TestExtractMenuPaths(t *testing.T) {
	document := `var item = new stMenuData(1, "status", 2, "off.png", "on.png", "html/status/userdevinfo.asp", 0);`
	paths := extractMenuPaths(document)
	if len(paths) != 1 || paths[0] != "/html/status/userdevinfo.asp" {
		t.Fatalf("paths = %#v", paths)
	}
}

func TestCounterIdentifiersReturnsNamesOnly(t *testing.T) {
	fields := counterIdentifiers(`var BytesReceived = "100"; var txPackets = "2"; var Password = "secret";`)
	if len(fields) != 2 || fields[0] != "BytesReceived" || fields[1] != "txPackets" {
		t.Fatalf("fields = %#v", fields)
	}
}

func TestParseHuaweiWANStats(t *testing.T) {
	document := `
		var stats = new Array(
			new WanEthStats("wan.1", "1000", "10", "250", "4"),
			WanEthStats("wan.2", "3000", "20", "750", "8")
		);`
	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 4000 || upload != 1000 {
		t.Fatalf("download=%d upload=%d", download, upload)
	}
}

func TestParseHuaweiWANInfoStats(t *testing.T) {
	document := `
		function WaninfoStats(domain, BytesSent, BytesReceived) {}
		new WaninfoStats("wan.1", "250", "1000", "4", "10"),
		new WaninfoStats("wan.2", "750", "3000", "8", "20")
	`
	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 4000 || upload != 1000 {
		t.Fatalf("unexpected counters: download=%d upload=%d", download, upload)
	}
}

func TestParseHuaweiWANStatsRejectsMissingRecords(t *testing.T) {
	if _, _, err := parseHuaweiWANStats("var empty = true;"); err == nil {
		t.Fatal("expected missing counter error")
	}
}

func TestParseHuaweiUserDevices(t *testing.T) {
	recordedAt := time.Date(2026, time.August, 15, 12, 0, 0, 0, time.UTC)
	document := `new stUserDevInfoPTVDF("phone", "mobile", "192.168.100.20", "AA-BB-CC-DD-EE-FF", "Online", "SSID1", "", "", "domain", "", "0", "0", "", "")`
	devices, err := parseHuaweiUserDevices(document, recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 {
		t.Fatalf("devices = %#v", devices)
	}
	device := devices[0]
	if device.Hostname != "phone" || device.IPAddress != "192.168.100.20" || device.MACAddress != "aa:bb:cc:dd:ee:ff" || device.SSIDName != "SSID1" || device.ConnectionType != "Wi-Fi" || !device.Online || !device.LastSeen.Equal(recordedAt) {
		t.Fatalf("unexpected device: %#v", device)
	}
}

func TestParseHuaweiLANUserDevices(t *testing.T) {
	recordedAt := time.Date(2026, time.August, 15, 12, 0, 0, 0, time.UTC)
	document := `new USERDevice("domain", "192.168.100.21", "11:22:33:44:55:66", "SSID1", "IPv4", "phone", "1", "wifi", "", "tablet", "1", "0", "", "", "", "", "", "", "", "", "")`
	devices, err := parseHuaweiUserDevices(document, recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Hostname != "tablet" || devices[0].MACAddress != "11:22:33:44:55:66" || devices[0].SSIDName != "SSID1" || devices[0].ConnectionType != "wifi" || !devices[0].Online {
		t.Fatalf("unexpected devices: %#v", devices)
	}
}

func TestParseHuaweiLANUserDevicesWithHexEscapes(t *testing.T) {
	recordedAt := time.Date(2026, time.August, 15, 12, 0, 0, 0, time.UTC)
	document := `var UserDevinfo = new Array(new USERDevice("domain", "192\x2e168\x2e100\x2e21", "11\x3a22\x3a33\x3a44\x3a55\x3a66", "SSID1", "DHCP", "android", "Online", "WIFI", "", "Pixel\x2d9", "1", "1", "", "", "", "", "", "", "", "", "229"));`
	devices, err := parseHuaweiUserDevices(document, recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Hostname != "Pixel-9" || devices[0].IPAddress != "192.168.100.21" || devices[0].MACAddress != "11:22:33:44:55:66" || !devices[0].Online {
		t.Fatalf("unexpected devices: %#v", devices)
	}
}

func TestReferencedLocalPages(t *testing.T) {
	paths := referencedLocalPages(`$.get("getWanStats.asp"); load("../../common/data.asp");`, "/html/bbsp/waninfo/waninfo.asp")
	if len(paths) != 2 || paths[0] != "/html/bbsp/waninfo/getWanStats.asp" || paths[1] != "/html/common/data.asp" {
		t.Fatalf("paths = %#v", paths)
	}
}

func TestFunctionClues(t *testing.T) {
	clues := functionClues(`function InitWanStatsData() { $.ajax({ url: "/stats.asp", data: WanDomain }); }`, "InitWanStatsData")
	if len(clues) < 2 || clues[0] != "/stats.asp" {
		t.Fatalf("clues = %#v", clues)
	}
}

func TestSanitizedLinesContaining(t *testing.T) {
	lines := sanitizedLinesContaining(`var waninfos = GetStats("secret-domain");`, "waninfos")
	if len(lines) != 1 || lines[0] != `var waninfos = GetStats("<value>");` {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestParseHuaweiProductNameRejectsUnknownPage(t *testing.T) {
	if _, err := parseHuaweiProductName(`<html></html>`); err == nil {
		t.Fatal("expected missing product name error")
	}
}
