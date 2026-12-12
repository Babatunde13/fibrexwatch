package main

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

const (
	routerStartupBackoffMin = 5 * time.Second
	routerStartupBackoffMax = 5 * time.Minute
	// routerWaitHeartbeat keeps the worker shown as online, rather than
	// offline, while it waits for the router.
	routerWaitHeartbeat = 30 * time.Second
)

// huaweiConnector is the part of the Huawei adapter needed to open a session.
type huaweiConnector interface {
	Identity(ctx context.Context) (router.Identity, error)
	Authenticate(ctx context.Context) error
}

// connectHuawei identifies the ONT and opens a session. With wait set, it
// retries with exponential backoff until it succeeds or ctx is cancelled,
// because after a power cut the worker usually starts before the ONT.
// Credential rejections are paced by the adapter's login cooldown, so the wait
// lasts at least until the adapter allows the next login.
func connectHuawei(ctx context.Context, logger *slog.Logger, adapter huaweiConnector, status *routerWaitStatus, wait bool) error {
	identified := false
	delay := routerStartupBackoffMin
	for attempt := 1; ; attempt++ {
		err := connectHuaweiOnce(ctx, logger, adapter, &identified)
		if err == nil || !wait {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		retryIn := delay
		var deferred *router.LoginDeferredError
		if errors.As(err, &deferred) {
			retryIn = max(retryIn, time.Until(deferred.RetryAt))
		}
		logger.Warn("waiting for Huawei router", "attempt", attempt, "retryIn", retryIn.Round(time.Second), "error", err)
		message := fmt.Sprintf("Waiting for router (attempt %d, next in %s): %v", attempt, retryIn.Round(time.Second), err)
		if err := status.wait(ctx, retryIn, message); err != nil {
			return err
		}
		delay = min(delay*2, routerStartupBackoffMax)
	}
}

func connectHuaweiOnce(ctx context.Context, logger *slog.Logger, adapter huaweiConnector, identified *bool) error {
	if !*identified {
		identity, err := adapter.Identity(ctx)
		if err != nil {
			return err
		}
		*identified = true
		logger.Info("Huawei router discovered", "manufacturer", identity.Manufacturer, "model", identity.Model)
	}
	return adapter.Authenticate(ctx)
}

// routerWaitStatus reports the worker as waiting for the router through the
// worker_status heartbeat. A nil *routerWaitStatus only sleeps.
type routerWaitStatus struct {
	logger     *slog.Logger
	repository *store.Store
	status     store.WorkerStatus
}

func newRouterWaitStatus(ctx context.Context, logger *slog.Logger, repository *store.Store, source string) *routerWaitStatus {
	now := time.Now()
	status := store.WorkerStatus{Source: source, StartedAt: now}
	// Keep the previous attempt and success times so the UI still shows when
	// data was last collected.
	if previous, err := repository.GetWorkerStatus(ctx, source); err != nil {
		logger.Error("load worker status", "error", err)
	} else if previous != nil {
		status = *previous
		status.StartedAt = now
	}
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
	status.InstanceID = fmt.Sprintf("%s:%d", hostname, os.Getpid())
	return &routerWaitStatus{logger: logger, repository: repository, status: status}
}

// wait records message as the worker's last error and sleeps for d, refreshing
// the heartbeat periodically. It returns ctx.Err() if ctx is cancelled.
func (s *routerWaitStatus) wait(ctx context.Context, d time.Duration, message string) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	var heartbeat <-chan time.Time
	if s != nil {
		s.status.LastError = message
		s.update(ctx)
		ticker := time.NewTicker(routerWaitHeartbeat)
		defer ticker.Stop()
		heartbeat = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		case <-heartbeat:
			s.update(ctx)
		}
	}
}

func (s *routerWaitStatus) update(ctx context.Context) {
	s.status.HeartbeatAt = time.Now()
	if err := s.repository.UpdateWorkerStatus(ctx, s.status); err != nil {
		s.logger.Error("store worker waiting status", "error", err)
	}
}
