package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/local/mtn-fibrex/api/internal/router"
)

// capabilityRefreshInterval is how often the long-running worker re-reads the
// adapter's identity and capabilities, so a firmware change or a new worker
// write setting reaches the API without a restart.
const capabilityRefreshInterval = 24 * time.Hour

// capabilityProbeTimeout bounds one identity and capability read.
const capabilityProbeTimeout = 15 * time.Second

// capabilitySource is the part of a router adapter that describes the router.
type capabilitySource interface {
	Identity(ctx context.Context) (router.Identity, error)
	Capabilities(ctx context.Context) (router.Capabilities, error)
}

// capabilityWriter persists a source's identity and capabilities.
type capabilityWriter interface {
	UpsertRouterCapabilities(ctx context.Context, source string, identity router.Identity, capabilities router.Capabilities) error
}

// recordRouterCapabilities reads the adapter's identity and capabilities and
// stores them for source. A failed identity read is logged and the
// capabilities are still stored with an empty identity (the store keeps the
// previously known identity). A failed capability read stores nothing.
func recordRouterCapabilities(ctx context.Context, logger *slog.Logger, writer capabilityWriter, adapter capabilitySource, source string) error {
	probeContext, cancel := context.WithTimeout(ctx, capabilityProbeTimeout)
	defer cancel()
	capabilities, err := adapter.Capabilities(probeContext)
	if err != nil {
		return err
	}
	identity, err := adapter.Identity(probeContext)
	if err != nil {
		logger.Warn("read router identity; storing capabilities only", "source", source, "error", err)
		identity = router.Identity{}
	}
	return writer.UpsertRouterCapabilities(ctx, source, identity, capabilities)
}

// runCapabilityRefresh records the router's capabilities now and then every
// interval until ctx is cancelled. Failures are logged and retried on the next tick.
func runCapabilityRefresh(ctx context.Context, logger *slog.Logger, writer capabilityWriter, adapter capabilitySource, source string, interval time.Duration) {
	refresh := func() {
		if err := recordRouterCapabilities(ctx, logger, writer, adapter, source); err != nil && ctx.Err() == nil {
			logger.Error("store router capabilities", "source", source, "error", err)
		}
	}
	refresh()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
