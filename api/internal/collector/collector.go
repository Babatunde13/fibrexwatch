package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
	"github.com/local/mtn-fibrex/api/internal/store"
)

type Collector struct {
	logger   *slog.Logger
	store    *store.Store
	adapter  router.Adapter
	source   string
	interval time.Duration
	location *time.Location
	status   store.WorkerStatus
	loaded   bool
	// readings is the store used by collect and its result bookkeeping. It is the
	// same store as above, narrowed so tests can run without Postgres.
	readings collectionStore
	// deviceFailing tracks the device-capability state so that device failure and
	// recovery events are recorded on state changes only, not on every interval.
	deviceFailing bool
}

// collectionStore is the subset of the store that collection and result recording use.
type collectionStore interface {
	RecordConnectionReading(context.Context, string, router.TrafficCounters) error
	RecordDevices(context.Context, []router.Device, time.Time) error
	RecordDeviceCounters(context.Context, string, []router.DeviceTrafficCounters, time.Time) error
	RecordCollectorEvent(ctx context.Context, eventType, detail string) error
	RecordCollectorEventAt(ctx context.Context, eventType, detail string, occurredAt time.Time) error
	UpdateWorkerStatus(context.Context, store.WorkerStatus) error
}

// collectionResult holds the outcome of each router capability in one collection.
// wan decides collection success and backoff; devices covers the device list and
// per-device counters, which are optional and never fail the collection.
type collectionResult struct {
	wan     error
	devices error
}

func New(logger *slog.Logger, repository *store.Store, adapter router.Adapter, source string, interval time.Duration, location *time.Location) *Collector {
	now := time.Now()
	return &Collector{
		logger: logger, store: repository, readings: repository, adapter: adapter, source: source, interval: interval, location: location,
		status: store.WorkerStatus{Source: source, InstanceID: fmt.Sprintf("%s:%d", hostname(), os.Getpid()), StartedAt: now, HeartbeatAt: now},
	}
}

func (c *Collector) Run(ctx context.Context) {
	c.loadPreviousStatus(ctx)
	c.runScheduledReport(ctx)
	c.runCollection(ctx)
	next := time.NewTimer(c.interval)
	requests := time.NewTicker(2 * time.Second)
	heartbeat := time.NewTicker(10 * time.Second)
	reports := time.NewTicker(time.Minute)
	defer next.Stop()
	defer requests.Stop()
	defer heartbeat.Stop()
	defer reports.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
			delay := c.runCollection(ctx)
			next.Reset(delay)
		case <-requests.C:
			c.runDeviceControl(ctx)
			c.runRouterScan(ctx)
			requestID, err := c.store.PendingCollectionRequest(ctx, c.source)
			if err != nil {
				c.logger.Error("poll collection requests", "error", err)
				continue
			}
			if requestID != 0 {
				collectionErr := c.collect(ctx)
				c.recordResult(ctx, collectionErr)
				if err := c.store.CompleteCollectionRequest(ctx, requestID, collectionErr); err != nil {
					c.logger.Error("complete collection request", "error", err)
				}
			}
		case <-heartbeat.C:
			c.status.HeartbeatAt = time.Now()
			if err := c.store.UpdateWorkerStatus(ctx, c.status); err != nil {
				c.logger.Error("store worker heartbeat", "error", err)
			}
		case <-reports.C:
			c.runScheduledReport(ctx)
		}
	}
}

func (c *Collector) RunOnce(ctx context.Context) error {
	c.loadPreviousStatus(ctx)
	c.runDeviceControl(ctx)
	c.runRouterScan(ctx)
	err := c.collect(ctx)
	c.recordResult(ctx, err)
	// Reports wait for the first reading after a period closes, which may be this one.
	c.runScheduledReport(ctx)
	return err
}

func (c *Collector) runScheduledReport(ctx context.Context) {
	report, err := c.store.GenerateScheduledReport(ctx, c.source, c.location.String(), time.Now().In(c.location))
	if err != nil {
		c.logger.Error("generate scheduled report", "error", err)
		return
	}
	if report == nil {
		return
	}
	message := fmt.Sprintf("%s usage report is ready for %s to %s.", report.Frequency, report.PeriodStart.Format(time.DateOnly), report.PeriodEnd.Format(time.DateOnly))
	if err := c.store.RecordCollectorEvent(ctx, "report_ready", message); err != nil {
		c.logger.Error("store report ready event", "error", err)
	}
	c.logger.Info("scheduled report generated", "reportId", report.ID, "frequency", report.Frequency)
}

type routerDiscoveryAdapter interface {
	Discovery(context.Context) (router.HuaweiDiscovery, error)
}

func (c *Collector) runRouterScan(ctx context.Context) {
	requestID, err := c.store.PendingRouterScan(ctx, c.source)
	if err != nil {
		c.logger.Error("poll router scan requests", "error", err)
		return
	}
	if requestID == 0 {
		return
	}
	adapter, supported := c.adapter.(routerDiscoveryAdapter)
	if !supported {
		err = router.ErrCapabilityUnsupported
	} else {
		scanContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var discovery router.HuaweiDiscovery
		discovery, err = adapter.Discovery(scanContext)
		if completeErr := c.store.CompleteRouterScan(ctx, requestID, discovery, err); completeErr != nil {
			c.logger.Error("complete router scan", "error", completeErr)
		}
		return
	}
	if completeErr := c.store.CompleteRouterScan(ctx, requestID, nil, err); completeErr != nil {
		c.logger.Error("complete router scan", "error", completeErr)
	}
}

func (c *Collector) runDeviceControl(ctx context.Context) {
	request, err := c.store.PendingDeviceControl(ctx)
	if err != nil {
		c.logger.Error("poll device control requests", "error", err)
		return
	}
	if request == nil {
		return
	}
	controlErr := c.adapter.BlockDevice(ctx, router.DeviceBlockRequest{
		MACAddress: request.MACAddress,
		SSIDName:   request.SSIDName,
		DeviceName: request.DeviceName,
	})
	if err := c.store.CompleteDeviceControl(ctx, request.ID, request.DeviceID, controlErr); err != nil {
		c.logger.Error("complete device control request", "requestId", request.ID, "error", err)
		return
	}
	if errors.Is(controlErr, router.ErrCapabilityUnsupported) ||
		errors.Is(controlErr, router.ErrMACFilterNotBlacklist) ||
		errors.Is(controlErr, router.ErrMACFilterDisabled) ||
		errors.Is(controlErr, router.ErrMACFilterEntryInUse) {
		// Refused before writing to the router; the reason is stored on the request.
		c.logger.Warn("router device block refused", "deviceId", request.DeviceID, "reason", controlErr)
		return
	}
	if controlErr != nil {
		c.logger.Error("block router device", "deviceId", request.DeviceID, "error", controlErr)
		return
	}
	c.logger.Info("router device blocked", "deviceId", request.DeviceID, "macAddress", request.MACAddress)
}

func (c *Collector) runCollection(ctx context.Context) time.Duration {
	err := c.collect(ctx)
	c.recordResult(ctx, err)
	if err == nil {
		return c.interval
	}
	delay := 5 * time.Second * time.Duration(1<<min(c.status.ConsecutiveFailures-1, 6))
	if delay > c.interval {
		return c.interval
	}
	return delay
}

func (c *Collector) recordResult(ctx context.Context, collectionErr error) {
	now := time.Now()
	previousSuccess := c.status.LastSuccessAt
	previousFailures := c.status.ConsecutiveFailures
	c.status.HeartbeatAt = now
	c.status.LastAttemptAt = &now
	if collectionErr == nil {
		if previousSuccess != nil {
			gap := now.Sub(*previousSuccess)
			if previousFailures > 0 {
				c.recordRecovery(ctx, now, max(gap-c.interval, 0))
			} else if gap > 2*c.interval {
				interruptedAt := previousSuccess.Add(c.interval)
				downtime := now.Sub(interruptedAt)
				c.recordEventAt(ctx, "collection_interrupted", "No readings were collected for "+formatDuration(downtime)+". The worker or laptop may have been suspended.", interruptedAt)
				c.recordRecovery(ctx, now, downtime)
			}
		}
		c.status.LastSuccessAt = &now
		c.status.LastError = ""
		c.status.ConsecutiveFailures = 0
	} else {
		c.status.LastError = collectionErr.Error()
		c.status.ConsecutiveFailures++
		c.logger.Error("collect router data", "error", collectionErr, "consecutiveFailures", c.status.ConsecutiveFailures)
		if c.status.ConsecutiveFailures == 1 {
			if err := c.readings.RecordCollectorEvent(ctx, "collection_failed", collectionErr.Error()); err != nil {
				c.logger.Error("store collector event", "error", err)
			}
			c.recordEventAt(ctx, "collection_interrupted", "Collection stopped after the router became unreachable.", now)
		}
	}
	if err := c.readings.UpdateWorkerStatus(ctx, c.status); err != nil {
		c.logger.Error("store worker status", "error", err)
	}
}

func (c *Collector) loadPreviousStatus(ctx context.Context) {
	if c.loaded {
		return
	}
	c.loaded = true
	previous, err := c.store.GetWorkerStatus(ctx, c.source)
	if err != nil {
		c.logger.Error("load previous worker status", "error", err)
		return
	}
	if previous == nil {
		return
	}
	c.status.LastAttemptAt = previous.LastAttemptAt
	c.status.LastSuccessAt = previous.LastSuccessAt
	c.status.LastError = previous.LastError
	c.status.ConsecutiveFailures = previous.ConsecutiveFailures
}

func (c *Collector) recordRecovery(ctx context.Context, recoveredAt time.Time, downtime time.Duration) {
	c.recordEventAt(ctx, "collection_recovered", "Collection resumed after "+formatDuration(downtime)+" without a successful reading.", recoveredAt)
}

func (c *Collector) recordEventAt(ctx context.Context, eventType, message string, occurredAt time.Time) {
	if err := c.readings.RecordCollectorEventAt(ctx, eventType, message, occurredAt); err != nil {
		c.logger.Error("store collector event", "eventType", eventType, "error", err)
	}
}

func formatDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	duration = duration.Round(time.Second)
	if duration < time.Minute {
		return duration.String()
	}
	minutes := int(duration / time.Minute)
	days := minutes / (24 * 60)
	hours := (minutes % (24 * 60)) / 60
	remainingMinutes := minutes % 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, hours, remainingMinutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, remainingMinutes)
	}
	return fmt.Sprintf("%dm", remainingMinutes)
}

// collect reads the router and returns the WAN error only. A WAN success counts as a
// successful collection even if device data could not be read; device failures are
// recorded as their own lower-severity events instead.
func (c *Collector) collect(ctx context.Context) error {
	result := c.collectCapabilities(ctx)
	if result.wan == nil {
		c.recordDeviceResult(ctx, result.devices)
	}
	return result.wan
}

// collectCapabilities collects WAN counters, then device data when the WAN reading
// was stored. Device collection is skipped after a WAN failure.
func (c *Collector) collectCapabilities(ctx context.Context) collectionResult {
	reading, err := c.adapter.ConnectionCounters(ctx)
	if err != nil {
		return collectionResult{wan: fmt.Errorf("collect router counters: %w", err)}
	}
	if err := c.readings.RecordConnectionReading(ctx, c.source, reading); err != nil {
		return collectionResult{wan: fmt.Errorf("store router counters: %w", err)}
	}
	c.logger.Debug("router counters collected", "recordedAt", reading.RecordedAt)
	return collectionResult{devices: c.collectDevices(ctx, reading.RecordedAt)}
}

// collectDevices collects the device list and per-device counters independently, so
// one failing does not skip the other. Unsupported capabilities are not errors.
func (c *Collector) collectDevices(ctx context.Context, recordedAt time.Time) error {
	var listErr, countersErr error
	devices, err := c.adapter.ConnectedDevices(ctx)
	if err != nil && !errors.Is(err, router.ErrCapabilityUnsupported) {
		listErr = fmt.Errorf("collect connected devices: %w", err)
	} else if err == nil {
		if err := c.readings.RecordDevices(ctx, devices, recordedAt); err != nil {
			listErr = fmt.Errorf("store connected devices: %w", err)
		}
	}
	deviceCounters, err := c.adapter.DeviceCounters(ctx)
	if err != nil && !errors.Is(err, router.ErrCapabilityUnsupported) {
		countersErr = fmt.Errorf("collect device counters: %w", err)
	} else if err == nil {
		if err := c.readings.RecordDeviceCounters(ctx, c.source, deviceCounters, recordedAt); err != nil {
			countersErr = fmt.Errorf("store device counters: %w", err)
		}
	}
	if listErr != nil && countersErr != nil {
		return fmt.Errorf("%w; %w", listErr, countersErr)
	}
	return errors.Join(listErr, countersErr)
}

// recordDeviceResult logs every device collection failure but records a collector
// event only when the device state changes, to avoid one event per interval.
func (c *Collector) recordDeviceResult(ctx context.Context, deviceErr error) {
	if deviceErr != nil {
		c.logger.Warn("collect router device data", "error", deviceErr)
		if !c.deviceFailing {
			c.deviceFailing = true
			message := "WAN readings were saved, but device data could not be collected: " + deviceErr.Error()
			c.recordEventAt(ctx, "device_collection_failed", message, time.Now())
		}
		return
	}
	if c.deviceFailing {
		c.deviceFailing = false
		c.recordEventAt(ctx, "device_collection_recovered", "Device data collection resumed.", time.Now())
	}
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "unknown"
	}
	return name
}
