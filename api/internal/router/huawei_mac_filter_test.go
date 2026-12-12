package router

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

const blacklistFilterPage = `<script>
var enableFilter = '1';
var FilterMode = '0';
</script>
<input type="hidden" name="x.X_HW_Token" value="control-token">`

var testBlockRequest = DeviceBlockRequest{
	MACAddress: "2e:5b:26:bb:fc:8a",
	SSIDName:   "SSID-1",
	DeviceName: "Pixel-9-Pro",
}

// filterEntry renders entry 1 the way the MAC-filter page lists it.
func filterEntry(mac string) string {
	return `var WLANMacFilter = new Array(new stWLANMacFilter(` +
		`"InternetGatewayDevice.X_HW_Security.WLANMacFilter.1","SSID1","` + mac + `","Old-Phone"),null);`
}

// newMACFilterTestAdapter returns an authenticated adapter whose transport
// serves page as the MAC-filter page and counts POSTs to set.cgi. After a
// POST it serves afterSet instead, when afterSet is not empty.
func newMACFilterTestAdapter(t *testing.T, page string, writes bool, onSet func(*http.Request)) (*HuaweiAdapter, *int) {
	return newMACFilterTestAdapterAfterSet(t, page, "", writes, onSet)
}

func newMACFilterTestAdapterAfterSet(t *testing.T, page, afterSet string, writes bool, onSet func(*http.Request)) (*HuaweiAdapter, *int) {
	t.Helper()
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret", WithRouterWrites(writes))
	if err != nil {
		t.Fatal(err)
	}
	adapter.authenticated = true
	var sets int
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := ""
		switch r.URL.Path {
		case huaweiWLANMACFilterPagePath:
			body = page
			if sets > 0 && afterSet != "" {
				body = afterSet
			}
		case "/html/bbsp/wlanmacfilter/set.cgi":
			sets++
			if onSet != nil {
				onSet(r)
			}
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	return adapter, &sets
}

func TestHuaweiBlockDevice(t *testing.T) {
	afterSet := blacklistFilterPage + filterEntry("2E:5B:26:BB:FC:8A")
	adapter, sets := newMACFilterTestAdapterAfterSet(t, blacklistFilterPage, afterSet, true, func(r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"x.SourceMACAddress": "2e:5b:26:bb:fc:8a",
			"x.SSIDName":         "SSID-1",
			"x.DeviceName":       "Pixel-9-Pro",
			"x.Enable":           "1",
			"x.X_HW_Token":       "control-token",
		}
		for field, value := range want {
			if got := r.Form.Get(field); got != value {
				t.Errorf("%s = %q, want %q", field, got, value)
			}
		}
		if got := r.Header.Get("Referer"); got != "http://router.test"+huaweiWLANMACFilterPagePath {
			t.Errorf("referer = %q", got)
		}
	})
	if err := adapter.BlockDevice(context.Background(), testBlockRequest); err != nil {
		t.Fatal(err)
	}
	if *sets != 1 {
		t.Fatalf("set.cgi calls = %d, want 1", *sets)
	}
}

func TestHuaweiBlockDeviceRewritesOwnEntry(t *testing.T) {
	page := blacklistFilterPage + filterEntry("2e-5b-26-bb-fc-8a")
	adapter, sets := newMACFilterTestAdapter(t, page, true, nil)
	if err := adapter.BlockDevice(context.Background(), testBlockRequest); err != nil {
		t.Fatal(err)
	}
	if *sets != 1 {
		t.Fatalf("set.cgi calls = %d, want 1", *sets)
	}
}

func TestHuaweiBlockDeviceFailsWhenWriteNotConfirmed(t *testing.T) {
	adapter, sets := newMACFilterTestAdapter(t, blacklistFilterPage, true, nil)
	err := adapter.BlockDevice(context.Background(), testBlockRequest)
	if err == nil || !strings.Contains(err.Error(), "does not hold") {
		t.Fatalf("error = %v, want unconfirmed write", err)
	}
	if *sets != 1 {
		t.Fatalf("set.cgi calls = %d, want 1", *sets)
	}
}

func TestHuaweiBlockDeviceDisabledByDefault(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret")
	if err != nil {
		t.Fatal(err)
	}
	var requests int
	adapter.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("unexpected request")
	})
	err = adapter.BlockDevice(context.Background(), testBlockRequest)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("error = %v, want ErrCapabilityUnsupported", err)
	}
	if requests != 0 {
		t.Fatalf("requests = %d, want none before the writes check", requests)
	}
	capabilities, err := adapter.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if capabilities.DeviceBlocking {
		t.Fatal("DeviceBlocking = true with writes disabled")
	}
}

func TestHuaweiCapabilitiesReportBlockingWhenWritesEnabled(t *testing.T) {
	adapter, err := NewHuaweiAdapter("http://router.test", false, "admin", "secret", WithRouterWrites(true))
	if err != nil {
		t.Fatal(err)
	}
	capabilities, err := adapter.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !capabilities.DeviceBlocking {
		t.Fatal("DeviceBlocking = false with writes enabled")
	}
}

func TestHuaweiBlockDeviceRefusesWithoutWriting(t *testing.T) {
	tests := map[string]struct {
		page string
		want error
	}{
		"whitelist": {
			page: `var enableFilter = '1'; var FilterMode = '1'; var token = 'control-token';`,
			want: ErrMACFilterNotBlacklist,
		},
		"unknown mode": {
			page: `<input type="hidden" name="x.X_HW_Token" value="control-token">`,
			want: ErrMACFilterNotBlacklist,
		},
		"entry 1 holds another device": {
			page: blacklistFilterPage + filterEntry("AA:BB:CC:DD:EE:FF"),
			want: ErrMACFilterEntryInUse,
		},
		"entry 1 MAC unreadable": {
			page: blacklistFilterPage +
				`new stWLANMacFilter("InternetGatewayDevice.X_HW_Security.WLANMacFilter.1.","SSID1","","x")`,
			want: ErrMACFilterEntryInUse,
		},
		"filtering disabled": {
			page: `var enableFilter = '0'; var FilterMode = '0'; var token = 'control-token';`,
			want: ErrMACFilterDisabled,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			adapter, sets := newMACFilterTestAdapter(t, test.page, true, nil)
			err := adapter.BlockDevice(context.Background(), testBlockRequest)
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
			if *sets != 0 {
				t.Fatalf("set.cgi calls = %d, want 0", *sets)
			}
		})
	}
}

func TestParseHuaweiMACFilterState(t *testing.T) {
	on, off := true, false
	tests := map[string]struct {
		page    string
		mode    macFilterMode
		enabled *bool
	}{
		"blacklist enabled": {
			page: "var enableFilter = '1';\nvar FilterMode = '0';\n",
			mode: macFilterModeBlacklist, enabled: &on,
		},
		"whitelist via TR-069 names": {
			page: `var X_HW_WlanMacFilterRight = "1"; var X_HW_WlanMacFilterPolicy = "1";`,
			mode: macFilterModeWhitelist, enabled: &on,
		},
		"unquoted values": {
			page: "var WlanMacFilterRight = 0;\nvar WlanMacFilterPolicy = 0;\n",
			mode: macFilterModeBlacklist, enabled: &off,
		},
		"object literal words": {
			page: `var cfg = {MacFilterEnable: 'true', MacFilterMode: 'blacklist'};`,
			mode: macFilterModeBlacklist, enabled: &on,
		},
		"missing": {
			page: `<html><body>MAC filter</body></html>`,
			mode: macFilterModeUnknown,
		},
		"unrendered template": {
			page: `var FilterMode = '<%HW_WEB_GetParaByDomainName(InternetGatewayDevice.X_HW_Security.X_HW_WlanMacFilterPolicy);%>';`,
			mode: macFilterModeUnknown,
		},
		"unrecognised value": {
			page: `var FilterMode = '7';`,
			mode: macFilterModeUnknown,
		},
		"conflicting values": {
			page: `var FilterMode = '0'; var WlanMacFilterPolicy = '1';`,
			mode: macFilterModeUnknown,
		},
		"comparisons are not assignments": {
			page: `if (FilterMode == '1') { show(); }`,
			mode: macFilterModeUnknown,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			state := parseHuaweiMACFilterState(test.page)
			if state.Mode != test.mode {
				t.Fatalf("mode = %q, want %q", state.Mode, test.mode)
			}
			switch {
			case test.enabled == nil && state.Enabled != nil:
				t.Fatalf("enabled = %t, want unknown", *state.Enabled)
			case test.enabled != nil && state.Enabled == nil:
				t.Fatalf("enabled unknown, want %t", *test.enabled)
			case test.enabled != nil && *state.Enabled != *test.enabled:
				t.Fatalf("enabled = %t, want %t", *state.Enabled, *test.enabled)
			}
		})
	}
}

func TestParseHuaweiPageTokenVariable(t *testing.T) {
	token, err := parseHuaweiPageToken(`var token = 'settings-token';`)
	if err != nil {
		t.Fatal(err)
	}
	if token != "settings-token" {
		t.Fatalf("token = %q", token)
	}
}
