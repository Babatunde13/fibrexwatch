package router

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Synthetic WAN domains shaped like the TR-098 paths the ONT reports. The
// Huawei pages escape "." as \x2e, which the TR-069 record uses to cover it.
const (
	testTR069WAN    = `InternetGatewayDevice\x2eWANDevice\x2e1\x2eWANConnectionDevice\x2e1\x2eWANIPConnection\x2e1`
	testInternetWAN = "InternetGatewayDevice.WANDevice.1.WANConnectionDevice.2.WANPPPConnection.1"
	testVoIPWAN     = "InternetGatewayDevice.WANDevice.1.WANConnectionDevice.3.WANIPConnection.1"
)

// testWANList is a wan_list_info.asp style document: one record per WAN with
// the connection name and X_HW_SERVICELIST among other string fields.
const testWANList = `
	function WanIP(domain, Enable, Name, X_HW_SERVICELIST, ConnectionType) {}
	var WanIp = new Array(
		new WanIP("` + testTR069WAN + `", "1", "1_TR069_R_VID_2002", "TR069", "IP_Routed"),
		new WanIP("` + testVoIPWAN + `", "1", "3_VOIP_R_VID_30", "VOIP", "IP_Routed"),
		null);
	var WanPpp = new Array(
		new WanPPP("` + testInternetWAN + `", "1", "2_INTERNET_R_VID_10", "INTERNET", "IP_Routed"),
		null);
`

func TestSelectHuaweiInternetWANsDeduplicatesDomains(t *testing.T) {
	// The same WAN reported by the IP and PPP statistics pages, plus the
	// WaninfoStats view of it on waninfo.asp.
	document := strings.Join([]string{
		`new WanEthStats("` + testInternetWAN + `", "5000", "50", "1000", "10")`,
		`new WanEthStats("` + testInternetWAN + `.", "5000", "50", "1000", "10")`,
		`new WaninfoStats("` + testInternetWAN + `", "1000", "5000", "10", "50")`,
	}, "\n")

	selection, err := selectHuaweiInternetWANs(document)
	if err != nil {
		t.Fatal(err)
	}
	if len(selection.Counters) != 1 || selection.ByServiceType {
		t.Fatalf("selection = %#v, want one untyped WAN", selection)
	}
	download, upload, err := sumHuaweiWANCounters(selection.Counters)
	if err != nil {
		t.Fatal(err)
	}
	if download != 5000 || upload != 1000 {
		t.Fatalf("download=%d upload=%d, want 5000 and 1000", download, upload)
	}
}

func TestSelectHuaweiInternetWANsKeepsFirstRecordForDomain(t *testing.T) {
	document := `
		new WanEthStats("wan.1", "100", "1", "10", "1")
		new WanEthStats("wan.1", "900", "9", "90", "9")`

	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 100 || upload != 10 {
		t.Fatalf("download=%d upload=%d, want the first record", download, upload)
	}
}

func TestSelectHuaweiInternetWANsExcludesManagementAndVoIP(t *testing.T) {
	document := testWANList + `
		new WanEthStats("` + testTR069WAN + `", "700", "7", "300", "3")
		new WanEthStats("` + testInternetWAN + `", "5000", "50", "1000", "10")
		new WanEthStats("` + testVoIPWAN + `", "200", "2", "100", "1")`

	selection, err := selectHuaweiInternetWANs(document)
	if err != nil {
		t.Fatal(err)
	}
	if !selection.ByServiceType || len(selection.Counters) != 1 ||
		selection.Counters[0].Domain != testInternetWAN {
		t.Fatalf("selection = %#v, want only the INTERNET WAN", selection)
	}
}

func TestSelectHuaweiInternetWANsIncludesCombinedServiceList(t *testing.T) {
	document := `
		new WanPPP("wan.1", "1", "1_TR069_INTERNET_R_VID_10", "TR069_INTERNET")
		new WanIP("wan.2", "1", "2_VOIP_R_VID_30", "VOIP")
		new WanEthStats("wan.1", "5000", "50", "1000", "10")
		new WanEthStats("wan.2", "200", "2", "100", "1")`

	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 5000 || upload != 1000 {
		t.Fatalf("download=%d upload=%d, want only the TR069_INTERNET WAN", download, upload)
	}
}

func TestSelectHuaweiInternetWANsUsesConnectionNameWithoutServiceList(t *testing.T) {
	document := `
		new WanIP("wan.1", "1", "1_TR069_R_VID_2002")
		new WanPPP("wan.2", "1", "2_INTERNET_R_VID_10")
		new WaninfoStats("wan.1", "300", "700", "3", "7")
		new WaninfoStats("wan.2", "1000", "5000", "10", "50")`

	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 5000 || upload != 1000 {
		t.Fatalf("download=%d upload=%d, want only the INTERNET WAN", download, upload)
	}
}

func TestSelectHuaweiInternetWANsRejectsTR069Only(t *testing.T) {
	document := `
		new WanIP("wan.1", "1", "1_TR069_R_VID_2002", "TR069")
		new WanEthStats("wan.1", "700", "7", "300", "3")`

	if _, err := selectHuaweiInternetWANs(document); err == nil {
		t.Fatal("expected an error when only a TR-069 WAN has counters")
	}
}

func TestParseHuaweiWANCounterRecordsRejectsMalformedRecords(t *testing.T) {
	tests := map[string]string{
		"non-numeric counter": `new WanEthStats("wan.2", "not-a-number", "20", "750", "8")`,
		"too few fields":      `new WaninfoStats("wan.2", "750")`,
		"empty domain":        `new WanEthStats("", "3000", "20", "750", "8")`,
	}
	for name, record := range tests {
		t.Run(name, func(t *testing.T) {
			document := `new WanEthStats("wan.1", "1000", "10", "250", "4")` + "\n" + record
			if _, _, err := parseHuaweiWANStats(document); err == nil {
				t.Fatal("expected a parse error instead of a smaller total")
			}
		})
	}
}

func TestParseHuaweiWANCounterRecordsIgnoresDeclarations(t *testing.T) {
	document := `
		function WanEthStats(domain, BytesReceived, PacketsReceived, BytesSent, PacketsSent) {}
		new WanEthStats("wan.1", "1000", "10", "250", "4")`

	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 1000 || upload != 250 {
		t.Fatalf("download=%d upload=%d", download, upload)
	}
}

func TestHuaweiConnectionCountersRejectsMissingWAN(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	adapter.authenticated = true
	pppStats := `new WanEthStats("wan.2", "3000", "20", "750", "8")`
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		body := ""
		switch r.URL.Path {
		case huaweiWANInfoPath, huaweiWANListInfoPath:
		case huaweiWANStatsPaths[0]:
			body = `new WanEthStats("wan.1", "1000", "10", "250", "4")`
		case huaweiWANStatsPaths[1]:
			body = pppStats
		default:
			status = http.StatusNotFound
		}
		return &http.Response{
			StatusCode: status,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})

	counters, err := adapter.ConnectionCounters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if counters.DownloadBytes != 4000 || counters.UploadBytes != 1000 {
		t.Fatalf("unexpected counters: %#v", counters)
	}

	pppStats = ""
	if _, err := adapter.ConnectionCounters(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "wan.2") {
		t.Fatalf("err = %v, want a missing WAN error naming wan.2", err)
	}

	pppStats = `new WanEthStats("wan.2", "3100", "21", "760", "9")`
	counters, err = adapter.ConnectionCounters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if counters.DownloadBytes != 4100 || counters.UploadBytes != 1010 {
		t.Fatalf("unexpected counters after recovery: %#v", counters)
	}
}

func TestHuaweiAcceptWANSelectionRejectsLostServiceTypes(t *testing.T) {
	adapter := &HuaweiAdapter{}
	typed := huaweiWANSelection{
		Counters:      []huaweiWANCounter{{Domain: "wan.2", Download: 10, Upload: 5}},
		ByServiceType: true,
	}
	if err := adapter.acceptWANSelection(typed); err != nil {
		t.Fatal(err)
	}
	untyped := huaweiWANSelection{Counters: []huaweiWANCounter{
		{Domain: "wan.1", Download: 7, Upload: 3},
		{Domain: "wan.2", Download: 11, Upload: 6},
	}}
	if err := adapter.acceptWANSelection(untyped); err == nil {
		t.Fatal("expected an error when the WAN list loses its service types")
	}
}

func TestSelectHuaweiInternetWANsIgnoresMalformedExcludedWAN(t *testing.T) {
	document := testWANList + `
		new WanEthStats("` + testTR069WAN + `", "", "", "", "")
		new WanEthStats("` + testInternetWAN + `", "5000", "50", "1000", "10")
		new WanEthStats("` + testVoIPWAN + `", "200", "2")`

	download, upload, err := parseHuaweiWANStats(document)
	if err != nil {
		t.Fatal(err)
	}
	if download != 5000 || upload != 1000 {
		t.Fatalf("download=%d upload=%d, want only the INTERNET WAN", download, upload)
	}
}

func TestSelectHuaweiInternetWANsRejectsMalformedInternetWAN(t *testing.T) {
	document := testWANList + `
		new WanEthStats("` + testTR069WAN + `", "700", "7", "300", "3")
		new WanEthStats("` + testInternetWAN + `", "", "50", "1000", "10")`

	if _, err := selectHuaweiInternetWANs(document); err == nil {
		t.Fatal("expected a parse error for the counted INTERNET WAN")
	}
}

func TestHuaweiAcceptWANSelectionRejectsSourceChange(t *testing.T) {
	adapter := &HuaweiAdapter{}
	eth := huaweiWANSelection{Counters: []huaweiWANCounter{
		{Domain: "wan.1", Source: "WanEthStats", Download: 10, Upload: 5},
	}}
	if err := adapter.acceptWANSelection(eth); err != nil {
		t.Fatal(err)
	}
	info := huaweiWANSelection{Counters: []huaweiWANCounter{
		{Domain: "wan.1", Source: "WaninfoStats", Download: 12, Upload: 6},
	}}
	if err := adapter.acceptWANSelection(info); err == nil ||
		!strings.Contains(err.Error(), "source changed") {
		t.Fatalf("err = %v, want a source change error", err)
	}
}

func TestHuaweiAcceptWANSelectionRebaselinesAfterRepeatedRejections(t *testing.T) {
	adapter := &HuaweiAdapter{}
	both := huaweiWANSelection{Counters: []huaweiWANCounter{
		{Domain: "wan.1", Source: "WanEthStats"},
		{Domain: "wan.2", Source: "WanEthStats"},
	}}
	if err := adapter.acceptWANSelection(both); err != nil {
		t.Fatal(err)
	}
	onlyFirst := huaweiWANSelection{Counters: both.Counters[:1]}
	for i := 1; i < huaweiWANRebaselineAfter; i++ {
		if err := adapter.acceptWANSelection(onlyFirst); err == nil {
			t.Fatalf("rejection %d: expected a missing WAN error", i)
		}
	}
	if err := adapter.acceptWANSelection(onlyFirst); err != nil {
		t.Fatalf("expected the selection to be accepted as the new reference: %v", err)
	}
	if err := adapter.acceptWANSelection(onlyFirst); err != nil {
		t.Fatalf("expected the new reference to be kept: %v", err)
	}
	if err := adapter.acceptWANSelection(both); err != nil {
		t.Fatalf("expected an added WAN to be accepted: %v", err)
	}
	if err := adapter.acceptWANSelection(onlyFirst); err == nil {
		t.Fatal("expected the rejection count to restart after a rebaseline")
	}
}

// fakeWANRouter serves WAN pages, records the requested paths and advances the
// fake clock by the configured latency during each request.
type fakeWANRouter struct {
	pages    map[string]string
	status   map[string]int
	latency  map[string]time.Duration
	requests []string
}

// testWANStats is a WAN statistics page with an INTERNET and a TR-069 WAN.
const testWANStats = `
	new WanEthStats("` + testTR069WAN + `", "700", "7", "300", "3")
	new WanEthStats("` + testInternetWAN + `", "5000", "50", "1000", "10")`

func newWANTestAdapter(t *testing.T) (*HuaweiAdapter, *fakeClock, *fakeWANRouter) {
	t.Helper()
	fake := &fakeWANRouter{
		pages: map[string]string{
			huaweiWANInfoPath:      "",
			huaweiWANListInfoPath:  testWANList,
			huaweiWANStatsPaths[0]: testWANStats,
			huaweiWANStatsPaths[1]: "",
			huaweiDeviceInfoPath:   `var SysUpTime = '3600';`,
		},
		status:  map[string]int{},
		latency: map[string]time.Duration{},
	}
	adapter, clock := newPacedTestAdapter(t, nil)
	adapter.authenticated = true
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		fake.requests = append(fake.requests, r.URL.Path)
		clock.Advance(fake.latency[r.URL.Path])
		status := http.StatusOK
		body, ok := fake.pages[r.URL.Path]
		if !ok {
			status = http.StatusNotFound
		}
		if override := fake.status[r.URL.Path]; override != 0 {
			status = override
		}
		return &http.Response{
			StatusCode: status, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(body)), Request: r,
		}, nil
	})
	return adapter, clock, fake
}

// poll runs one ConnectionCounters call and returns the WAN pages it requested.
func (f *fakeWANRouter) poll(adapter *HuaweiAdapter) (TrafficCounters, []string, error) {
	f.requests = nil
	counters, err := adapter.ConnectionCounters(context.Background())
	wanPages := slices.DeleteFunc(slices.Clone(f.requests), func(path string) bool {
		return !slices.Contains(huaweiWANPaths, path)
	})
	return counters, wanPages, err
}

// mustPoll polls and checks the download total and the requested WAN pages.
func (f *fakeWANRouter) mustPoll(t *testing.T, adapter *HuaweiAdapter, download uint64, pages []string) TrafficCounters {
	t.Helper()
	counters, requested, err := f.poll(adapter)
	if err != nil {
		t.Fatal(err)
	}
	if counters.DownloadBytes != download {
		t.Fatalf("download = %d, want %d", counters.DownloadBytes, download)
	}
	if !slices.Equal(requested, pages) {
		t.Fatalf("requested WAN pages = %v, want %v", requested, pages)
	}
	return counters
}

var testReducedWANPaths = []string{huaweiWANListInfoPath, huaweiWANStatsPaths[0]}

func TestHuaweiConnectionCountersTimestampsCounterPage(t *testing.T) {
	adapter, clock, fake := newWANTestAdapter(t)
	fake.latency = map[string]time.Duration{
		huaweiWANInfoPath:      2 * time.Second,
		huaweiWANListInfoPath:  3 * time.Second,
		huaweiWANStatsPaths[0]: 4 * time.Second,
		huaweiWANStatsPaths[1]: 6 * time.Second,
		huaweiDeviceInfoPath:   7 * time.Second,
	}

	start := clock.Now()
	counters := fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
	if got := counters.RecordedAt.Sub(start); got != 7*time.Second {
		t.Fatalf("full fetch recorded at +%s, want the counter page midpoint +7s", got)
	}

	start = clock.Now()
	counters = fake.mustPoll(t, adapter, 5000, testReducedWANPaths)
	if got := counters.RecordedAt.Sub(start); got != 5*time.Second {
		t.Fatalf("reduced fetch recorded at +%s, want the counter page midpoint +5s", got)
	}
}

func TestHuaweiConnectionCountersTimestampsLatestCounterPage(t *testing.T) {
	adapter, clock, fake := newWANTestAdapter(t)
	fake.pages[huaweiWANListInfoPath] = ""
	fake.pages[huaweiWANInfoPath] = `new WanEthStats("wan.1", "1000", "10", "250", "4")`
	fake.pages[huaweiWANStatsPaths[0]] = `new WanEthStats("wan.2", "3000", "20", "750", "8")`
	for _, path := range huaweiWANPaths {
		fake.latency[path] = 2 * time.Second
	}

	start := clock.Now()
	counters := fake.mustPoll(t, adapter, 4000, huaweiWANPaths)
	if got := counters.RecordedAt.Sub(start); got != 5*time.Second {
		t.Fatalf("recorded at +%s, want the latest counter page midpoint +5s", got)
	}
}

func TestHuaweiConnectionCountersRefreshesAllPagesPeriodically(t *testing.T) {
	adapter, clock, fake := newWANTestAdapter(t)
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)

	// A second INTERNET WAN on a skipped page is found by the next full fetch.
	fake.pages[huaweiWANStatsPaths[1]] = `
		new WanPPP("wan.new", "4_INTERNET_R_VID_11", "INTERNET")
		new WanEthStats("wan.new", "40", "4", "20", "2")`
	clock.Advance(huaweiWANFullFetchInterval - time.Second)
	fake.mustPoll(t, adapter, 5000, testReducedWANPaths)
	clock.Advance(time.Second)
	fake.mustPoll(t, adapter, 5040, huaweiWANPaths)
}

func TestHuaweiConnectionCountersFallsBackToFullFetch(t *testing.T) {
	adapter, _, fake := newWANTestAdapter(t)
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)

	// The counters move to a page the reduced fetch skips.
	fake.pages[huaweiWANStatsPaths[0]] = ""
	fake.pages[huaweiWANStatsPaths[1]] = testWANStats
	fake.mustPoll(t, adapter, 5000, append(slices.Clone(testReducedWANPaths), huaweiWANPaths...))
	if adapter.wanRejections != 0 {
		t.Fatalf("rejections = %d, want none when the full fetch has the WAN", adapter.wanRejections)
	}
	fake.mustPoll(t, adapter, 5000, []string{huaweiWANListInfoPath, huaweiWANStatsPaths[1]})
}

func TestHuaweiConnectionCountersRejectsAfterFullFetchMissesWAN(t *testing.T) {
	adapter, _, fake := newWANTestAdapter(t)
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)

	fake.pages[huaweiWANStatsPaths[0]] = strings.ReplaceAll(testWANStats, testInternetWAN, "wan.other")
	fake.pages[huaweiWANStatsPaths[1]] = `
		new WanPPP("wan.other", "2_INTERNET_R_VID_10", "INTERNET")`
	for rejection := 1; rejection < huaweiWANRebaselineAfter; rejection++ {
		_, requested, err := fake.poll(adapter)
		if err == nil || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("rejection %d: err = %v, want a missing WAN error", rejection, err)
		}
		if len(requested) < len(huaweiWANPaths) {
			t.Fatalf("rejection %d judged without a full fetch: %v", rejection, requested)
		}
		if adapter.wanRejections != rejection {
			t.Fatalf("rejections = %d, want %d", adapter.wanRejections, rejection)
		}
	}
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
}

func TestHuaweiConnectionCountersNeverCountsTR069FromReducedFetch(t *testing.T) {
	everyPage := append(slices.Clone(testReducedWANPaths), huaweiWANPaths...)

	t.Run("counted WAN becomes TR-069", func(t *testing.T) {
		adapter, _, fake := newWANTestAdapter(t)
		fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
		fake.pages[huaweiWANListInfoPath] = strings.ReplaceAll(testWANList, "INTERNET", "TR069")
		_, requested, err := fake.poll(adapter)
		if err == nil || !slices.Equal(requested, everyPage) {
			t.Fatalf("err = %v, requested = %v; want an error after a full fetch", err, requested)
		}
	})
	t.Run("service types disappear", func(t *testing.T) {
		adapter, _, fake := newWANTestAdapter(t)
		fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
		fake.pages[huaweiWANListInfoPath] = ""
		_, requested, err := fake.poll(adapter)
		if err == nil || !slices.Equal(requested, everyPage) {
			t.Fatalf("err = %v, requested = %v; want an error after a full fetch", err, requested)
		}
	})
	t.Run("TR-069 WAN appears next to an untyped WAN", func(t *testing.T) {
		adapter, _, fake := newWANTestAdapter(t)
		fake.pages[huaweiWANListInfoPath] = ""
		fake.pages[huaweiWANStatsPaths[0]] = `new WanEthStats("` + testInternetWAN + `", "5000", "50", "1000", "10")`
		fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
		fake.mustPoll(t, adapter, 5000, testReducedWANPaths)
		fake.pages[huaweiWANListInfoPath] = testWANList
		fake.pages[huaweiWANStatsPaths[0]] = testWANStats
		fake.mustPoll(t, adapter, 5000, everyPage)
	})
}

func TestHuaweiConnectionCountersReloginResetsWANPages(t *testing.T) {
	adapter, _, fake := newWANTestAdapter(t)
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
	fake.mustPoll(t, adapter, 5000, testReducedWANPaths)

	pages := adapter.client.Transport
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		switch r.URL.Path {
		case "/asp/GetRandCount.asp":
			body = strings.Repeat("a", 32)
		case "/login.cgi", "/index.asp":
		default:
			return pages.RoundTrip(r)
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(body)), Request: r,
		}, nil
	})
	if err := adapter.reauthenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)
}

func TestHuaweiConnectionCountersReducedFetchErrorFailsPoll(t *testing.T) {
	adapter, _, fake := newWANTestAdapter(t)
	fake.mustPoll(t, adapter, 5000, huaweiWANPaths)

	fake.status[huaweiWANStatsPaths[0]] = http.StatusInternalServerError
	_, requested, err := fake.poll(adapter)
	if err == nil || !slices.Equal(requested, testReducedWANPaths) {
		t.Fatalf("err = %v, requested = %v; want an error without a full fetch", err, requested)
	}
	if adapter.wanRejections != 0 {
		t.Fatalf("rejections = %d, want none for a failed request", adapter.wanRejections)
	}
	delete(fake.status, huaweiWANStatsPaths[0])
	fake.mustPoll(t, adapter, 5000, testReducedWANPaths)
}
