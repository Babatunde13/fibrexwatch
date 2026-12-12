package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

// noDeviceCountersReason explains why per-device usage is unavailable on a router
// that does not expose persistent per-device byte counters.
const noDeviceCountersReason = "This router does not expose persistent per-device byte counters. " +
	"Accurate per-device totals require a supported gateway such as OpenWrt, OPNsense, or pfSense."

// noDeviceUsageInRangeReason is shown when the router supports per-device counters
// but no usage was recorded in the selected range.
const noDeviceUsageInRangeReason = "No per-device usage recorded in this range."

// routerCapabilityView is the /api/v1/router response. The field names are what the
// web client's RouterCapabilities type reads; identity fields are additive.
type routerCapabilityView struct {
	Adapter              string     `json:"adapter"`
	Manufacturer         string     `json:"manufacturer"`
	Model                string     `json:"model"`
	Firmware             string     `json:"firmware"`
	ConnectionCounters   bool       `json:"connectionCounters"`
	ConnectedDevices     bool       `json:"connectedDevices"`
	PerDeviceCounters    bool       `json:"perDeviceCounters"`
	DeviceBlocking       bool       `json:"deviceBlocking"`
	PerDeviceUsageReason string     `json:"perDeviceUsageReason"`
	Reported             bool       `json:"reported"`
	UpdatedAt            *time.Time `json:"updatedAt"`
}

// buildRouterCapabilityView describes the router behind source. A capability row
// written by the worker is authoritative for identity and capabilities. Blocking
// needs router writes enabled on both sides: the worker executes the write under
// its own ROUTER_WRITES_ENABLED, and the API's setting stays a kill switch that
// refuses to queue blocks. With no row (an older worker, or none has connected
// yet) it falls back to what the adapter name implies and leaves the model unknown.
func buildRouterCapabilityView(source string, record *store.RouterCapabilityRecord, apiWritesEnabled bool) routerCapabilityView {
	view := routerCapabilityView{Adapter: source}
	if record != nil {
		view.Manufacturer = record.Identity.Manufacturer
		view.Model = record.Identity.Model
		view.Firmware = record.Identity.Firmware
		view.ConnectionCounters = record.Capabilities.ConnectionCounters
		view.ConnectedDevices = record.Capabilities.ConnectedDevices
		view.PerDeviceCounters = record.Capabilities.DeviceCounters
		view.DeviceBlocking = record.Capabilities.DeviceBlocking && apiWritesEnabled
		view.Reported = true
		updatedAt := record.UpdatedAt
		view.UpdatedAt = &updatedAt
	} else {
		connected := source == "huawei-web"
		view.ConnectionCounters = connected || source == "simulated"
		view.ConnectedDevices = connected
		view.DeviceBlocking = connected && apiWritesEnabled
	}
	if !view.PerDeviceCounters {
		view.PerDeviceUsageReason = noDeviceCountersReason
	}
	return view
}

// routerCapabilityView loads the capability view for the resolved data source.
func (a *api) routerCapabilityView(ctx context.Context) (routerCapabilityView, error) {
	source := a.dataSource(ctx)
	record, err := a.store.GetRouterCapabilities(ctx, source)
	if err != nil {
		return routerCapabilityView{}, err
	}
	return buildRouterCapabilityView(source, record, a.cfg.RouterWritesEnabled), nil
}

func (a *api) routerCapabilities(w http.ResponseWriter, r *http.Request) {
	view, err := a.routerCapabilityView(r.Context())
	if err != nil {
		a.logger.Error("load router capabilities", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load router capabilities"})
		return
	}
	writeJSON(w, 200, view)
}

// deviceUsageReason explains an empty per-device usage range. It blames the router
// only when the router lacks per-device counters.
func deviceUsageReason(hasUsage, perDeviceCounters bool) string {
	switch {
	case hasUsage:
		return ""
	case !perDeviceCounters:
		return noDeviceCountersReason
	default:
		return noDeviceUsageInRangeReason
	}
}

func (a *api) status(w http.ResponseWriter, r *http.Request) {
	source := a.dataSource(r.Context())
	configured := source != "none"
	latest, err := a.store.LatestReadingTime(r.Context(), source)
	if err != nil {
		a.logger.Error("load collector status", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load collector status"})
		return
	}
	worker, err := a.store.GetWorkerStatus(r.Context(), source)
	if err != nil {
		a.logger.Error("load worker status", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load worker status"})
		return
	}
	activeMaintenance, err := a.store.ActiveMaintenance(r.Context(), source)
	if err != nil {
		a.logger.Error("load maintenance status", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load maintenance status"})
		return
	}
	state := "not-configured"
	workerOfflineAfter := max(2*a.cfg.CollectionInterval, 2*time.Minute)
	if configured && (worker == nil || time.Since(worker.HeartbeatAt) > workerOfflineAfter) {
		state = "worker-offline"
	} else if configured && worker.ConsecutiveFailures > 0 {
		state = "error"
	} else if configured && latest == nil {
		state = "awaiting-interface"
	} else if configured && time.Since(*latest) <= 2*a.cfg.CollectionInterval {
		state = "running"
	} else if configured {
		state = "stale"
	}
	writeJSON(w, 200, map[string]any{"routerConfigured": configured, "routerAddress": a.cfg.RouterAddress, "routerAdapter": source, "collectorState": state, "lastCollectedAt": latest, "collectionIntervalSeconds": int(a.cfg.CollectionInterval.Seconds()), "timezone": a.cfg.Timezone.String(), "worker": worker, "maintenance": activeMaintenance})
}
func (a *api) collectNow(w http.ResponseWriter, r *http.Request) {
	source := a.dataSource(r.Context())
	if source == "none" {
		writeJSON(w, 409, map[string]string{"error": "router collection is not configured"})
		return
	}
	queued, err := a.store.QueueCollection(r.Context(), source)
	if err != nil && !errors.As(err, new(*store.CollectionCooldownError)) {
		a.logger.Error("queue collection", "error", err)
	}
	writeCollectNowResponse(w, queued, err)
}

// writeCollectNowResponse maps the result of queueing an on-demand collection to
// an HTTP response: 202 for a new request, 200 when an existing pending request
// was reused, and 429 with Retry-After while the cooldown is active.
func writeCollectNowResponse(w http.ResponseWriter, queued store.QueuedCollection, err error) {
	var cooldown *store.CollectionCooldownError
	switch {
	case errors.As(err, &cooldown):
		seconds := retryAfterSeconds(cooldown.RetryAfter)
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":             "a collection ran moments ago; try again shortly",
			"retryAfterSeconds": seconds,
		})
	case err != nil:
		writeJSON(w, 500, map[string]string{"error": "queue collection"})
	case queued.Deduplicated:
		writeJSON(w, 200, map[string]any{"requestId": queued.ID, "status": "already-queued"})
	default:
		writeJSON(w, 202, map[string]any{"requestId": queued.ID, "status": "queued"})
	}
}

// retryAfterSeconds rounds a wait up to whole seconds, with a minimum of one, for
// the Retry-After header.
func retryAfterSeconds(wait time.Duration) int {
	seconds := int((wait + time.Second - 1) / time.Second)
	return max(seconds, 1)
}

func (a *api) collectorEvents(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeJSON(w, 400, map[string]string{"error": "limit must be between 1 and 200"})
			return
		}
		limit = parsed
	}
	events, err := a.store.ListCollectorEvents(r.Context(), limit)
	if err != nil {
		a.logger.Error("load collector events", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load collector events"})
		return
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

func (a *api) networkQuality(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if raw := r.URL.Query().Get("hours"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 168 {
			writeJSON(w, 400, map[string]string{"error": "hours must be between 1 and 168"})
			return
		}
		hours = parsed
	}
	readings, err := a.store.NetworkQualityHistory(r.Context(), a.dataSource(r.Context()), time.Now().Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		a.logger.Error("load network quality", "error", err)
		writeJSON(w, 500, map[string]string{"error": "load network quality"})
		return
	}
	writeJSON(w, 200, map[string]any{"hours": hours, "readings": readings})
}
