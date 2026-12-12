package httpapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
	"github.com/local/mtn-fibrex/api/internal/store"
)

func TestBuildRouterCapabilityViewUsesWorkerRow(t *testing.T) {
	updatedAt := time.Date(2026, time.December, 1, 8, 0, 0, 0, time.UTC)
	record := &store.RouterCapabilityRecord{
		Source:   "huawei-web",
		Identity: router.Identity{Manufacturer: "Huawei", Model: "TEST-MODEL", Firmware: "1.0"},
		Capabilities: router.Capabilities{
			ConnectionCounters: true, ConnectedDevices: true, DeviceCounters: true, DeviceBlocking: true,
		},
		UpdatedAt: updatedAt,
	}
	view := buildRouterCapabilityView("huawei-web", record, true)
	if !view.Reported || view.Model != "TEST-MODEL" || view.Manufacturer != "Huawei" || view.Firmware != "1.0" {
		t.Fatalf("identity not taken from row: %+v", view)
	}
	if !view.ConnectionCounters || !view.ConnectedDevices || !view.PerDeviceCounters || !view.DeviceBlocking {
		t.Fatalf("capabilities not taken from row: %+v", view)
	}
	if view.PerDeviceUsageReason != "" {
		t.Fatalf("reason = %q, want empty when per-device counters are supported", view.PerDeviceUsageReason)
	}
	if view.UpdatedAt == nil || !view.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("updatedAt = %v, want %v", view.UpdatedAt, updatedAt)
	}
}

func TestBuildRouterCapabilityViewAPIWritesOffDisablesBlocking(t *testing.T) {
	record := &store.RouterCapabilityRecord{
		Capabilities: router.Capabilities{ConnectionCounters: true, ConnectedDevices: true, DeviceBlocking: true},
	}
	// The worker reports blocking, but the API's write flag is off: the API must not queue blocks.
	if view := buildRouterCapabilityView("huawei-web", record, false); view.DeviceBlocking {
		t.Fatal("deviceBlocking = true, want false when the API's router writes are off")
	}
}

func TestBuildRouterCapabilityViewRowWithoutBlocking(t *testing.T) {
	record := &store.RouterCapabilityRecord{
		Capabilities: router.Capabilities{ConnectionCounters: true, ConnectedDevices: true},
	}
	// The API's write flag is on, but the worker reports writes off: blocking must be off.
	view := buildRouterCapabilityView("huawei-web", record, true)
	if view.DeviceBlocking {
		t.Fatal("deviceBlocking = true, want false when the worker reports no blocking")
	}
	if view.PerDeviceCounters || view.PerDeviceUsageReason != noDeviceCountersReason {
		t.Fatalf("per-device fields = %v %q", view.PerDeviceCounters, view.PerDeviceUsageReason)
	}
}

func TestBuildRouterCapabilityViewFallback(t *testing.T) {
	tests := []struct {
		name          string
		source        string
		writesEnabled bool
		want          routerCapabilityView
	}{
		{"huawei writes on", "huawei-web", true, routerCapabilityView{
			Adapter: "huawei-web", ConnectionCounters: true, ConnectedDevices: true, DeviceBlocking: true,
		}},
		{"huawei writes off", "huawei-web", false, routerCapabilityView{
			Adapter: "huawei-web", ConnectionCounters: true, ConnectedDevices: true,
		}},
		{"simulated", "simulated", true, routerCapabilityView{Adapter: "simulated", ConnectionCounters: true}},
		{"none", "none", true, routerCapabilityView{Adapter: "none"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			test.want.PerDeviceUsageReason = noDeviceCountersReason
			got := buildRouterCapabilityView(test.source, nil, test.writesEnabled)
			if got != test.want {
				t.Fatalf("view = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestRouterCapabilityViewJSONKeepsWebFieldNames(t *testing.T) {
	encoded, err := json.Marshal(buildRouterCapabilityView("huawei-web", nil, false))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"adapter", "connectionCounters", "connectedDevices", "perDeviceCounters",
		"deviceBlocking", "perDeviceUsageReason", "model",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("response is missing %q: %s", key, encoded)
		}
	}
	if decoded["model"] != "" {
		t.Errorf("fallback model = %v, want empty (unknown)", decoded["model"])
	}
}

func TestDeviceUsageReason(t *testing.T) {
	if got := deviceUsageReason(true, false); got != "" {
		t.Fatalf("with usage: %q, want empty", got)
	}
	if got := deviceUsageReason(false, false); got != noDeviceCountersReason {
		t.Fatalf("no counters: %q", got)
	}
	if got := deviceUsageReason(false, true); got != noDeviceUsageInRangeReason {
		t.Fatalf("counters but no rows: %q", got)
	}
}
