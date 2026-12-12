package main

import (
	"context"
	"flag"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/local/mtn-fibrex/api/internal/alerts"
	"github.com/local/mtn-fibrex/api/internal/collector"
	"github.com/local/mtn-fibrex/api/internal/config"
	"github.com/local/mtn-fibrex/api/internal/networkquality"
	"github.com/local/mtn-fibrex/api/internal/router"
	"github.com/local/mtn-fibrex/api/internal/store"
)

func main() {
	once := flag.Bool("once", false, "collect once and exit (for cron/systemd timers)")
	flag.Parse()
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	db.SetCollectionInterval(cfg.CollectionInterval)
	lockConnection, err := db.Acquire(ctx)
	if err != nil {
		logger.Error("acquire worker lock connection", "error", err)
		os.Exit(1)
	}
	defer lockConnection.Release()
	var locked bool
	// One lock per source: workers for different sources may share a database, but a
	// second worker for the same source is refused.
	lockKey := workerLockKey(cfg.RouterAdapter)
	if err := lockConnection.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil {
		logger.Error("acquire worker lock", "error", err)
		os.Exit(1)
	}
	if !locked {
		logger.Error("another ingestion worker is already running for this source", "source", cfg.RouterAdapter)
		os.Exit(1)
	}
	if err := pruneRetainedData(ctx, logger, db, cfg.RawRetentionDays, cfg.ReportRetentionDays); err != nil {
		logger.Error("prune retained data", "error", err)
		os.Exit(1)
	}
	// Start the daily pass and the alert engine before connecting, so retention keeps running
	// and an alert is raised while the worker waits for an unreachable router.
	alertEngine := newAlertEngine(logger, db, cfg)
	if !*once {
		go alertEngine.Run(ctx, alerts.EvaluationInterval)
		go runRetention(ctx, logger, db, cfg.RawRetentionDays, cfg.ReportRetentionDays)
	}

	adapter, source, err := configuredAdapter(ctx, logger, cfg, db, !*once)
	if err != nil && ctx.Err() != nil {
		logger.Info("ingestion worker stopped while waiting for the router")
		return
	}
	if err != nil {
		logger.Error("configure ingestion worker", "error", err)
		os.Exit(1)
	}
	logger.Info("ingestion worker started", "adapter", source, "interval", cfg.CollectionInterval)
	ingestor := collector.New(logger, db, adapter, source, cfg.CollectionInterval, cfg.Timezone)
	if *once {
		if err := recordRouterCapabilities(ctx, logger, db, adapter, source); err != nil {
			logger.Error("store router capabilities", "source", source, "error", err)
		}
		recordNetworkQuality(ctx, logger, db, networkquality.New(gatewayTarget(cfg.RouterAddress), cfg.NetworkQualityTargets, cfg.NetworkQualityDNSServer), source)
		err := ingestor.RunOnce(ctx)
		if alertErr := alertEngine.RunOnce(ctx); alertErr != nil {
			logger.Error("evaluate alerts", "error", alertErr)
		}
		if err != nil {
			logger.Error("one-shot ingestion failed", "error", err)
			os.Exit(1)
		}
		logger.Info("one-shot ingestion completed")
		return
	}
	go runCapabilityRefresh(ctx, logger, db, adapter, source, capabilityRefreshInterval)
	go runNetworkQuality(ctx, logger, db, networkquality.New(gatewayTarget(cfg.RouterAddress), cfg.NetworkQualityTargets, cfg.NetworkQualityDNSServer), source, cfg.NetworkQualityInterval)
	ingestor.Run(ctx)
	logger.Info("ingestion worker stopped")
}

func newAlertEngine(logger *slog.Logger, db *store.Store, cfg config.Config) *alerts.Engine {
	options := alerts.Options{
		Source:             cfg.RouterAdapter,
		CollectionInterval: cfg.CollectionInterval,
		QualityInterval:    cfg.NetworkQualityInterval,
		Timezone:           cfg.Timezone,
	}
	if cfg.AlertWebhookURL != "" {
		options.Notifier = alerts.NewWebhook(cfg.AlertWebhookURL)
	}
	return alerts.NewEngine(logger, db, options)
}

func runNetworkQuality(ctx context.Context, logger *slog.Logger, repository *store.Store, prober *networkquality.Prober, source string, interval time.Duration) {
	recordNetworkQuality(ctx, logger, repository, prober, source)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			recordNetworkQuality(ctx, logger, repository, prober, source)
		}
	}
}

// networkQualityHistoryLimit is how many stored checks are replayed to rebuild the
// alert state; it covers a day at the default five-minute interval.
const networkQualityHistoryLimit = 288

func recordNetworkQuality(ctx context.Context, logger *slog.Logger, repository *store.Store, prober *networkquality.Prober, source string) {
	// Without the history the reading could confirm a change that would never be reported, so
	// the check is skipped; the next one picks up from the stored readings.
	history, err := repository.RecentNetworkQuality(ctx, source, networkQualityHistoryLimit)
	if err != nil {
		logger.Error("load network quality history", "error", err)
		return
	}
	probeContext, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	reading := prober.Probe(probeContext)
	if ctx.Err() != nil {
		// Shutting down: the cancelled probes look like an outage.
		return
	}
	events := networkquality.NewTracker(history).Observe(reading)
	if err := repository.RecordNetworkQuality(ctx, source, reading, events); err != nil {
		logger.Error("store network quality", "error", err)
	}
}

func gatewayTarget(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Hostname() == "" {
		return ""
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(parsed.Hostname(), port)
}

// configuredAdapter builds the configured router adapter. With waitForRouter
// set, a Huawei ONT that is unreachable or rejects the login is waited for
// instead of failing startup; one-shot runs fail on the first error.
func configuredAdapter(ctx context.Context, logger *slog.Logger, cfg config.Config, db *store.Store, waitForRouter bool) (router.Adapter, string, error) {
	switch cfg.RouterAdapter {
	case "simulated":
		return router.NewSimulatedAdapter(), "simulated", nil
	case "huawei-web":
		adapter, err := router.NewHuaweiAdapter(
			cfg.RouterAddress, cfg.RouterInsecureTLS, cfg.RouterUsername, cfg.RouterPassword,
			router.WithRouterWrites(cfg.RouterWritesEnabled),
		)
		if err != nil {
			return nil, "", err
		}
		if !adapter.HasCredentials() {
			return nil, "", router.ErrCredentialsRequired
		}
		var waitStatus *routerWaitStatus
		if waitForRouter {
			waitStatus = newRouterWaitStatus(ctx, logger, db, "huawei-web")
		}
		if err := connectHuawei(ctx, logger, adapter, waitStatus, waitForRouter); err != nil {
			return nil, "", err
		}
		logger.Info("Huawei router session authenticated")
		logger.Info("Huawei router writes", "enabled", cfg.RouterWritesEnabled)
		if cfg.RouterDiscovery {
			if err := logDiscovery(ctx, logger, adapter); err != nil {
				return nil, "", err
			}
		}
		return adapter, "huawei-web", nil
	case "none":
		return nil, "", configError("ROUTER_ADAPTER is none; configure an adapter before starting the worker")
	default:
		return nil, "", configError("unsupported ROUTER_ADAPTER: " + cfg.RouterAdapter)
	}
}

type configError string

func (e configError) Error() string { return string(e) }

func logDiscovery(ctx context.Context, logger *slog.Logger, adapter *router.HuaweiAdapter) error {
	discovery, err := adapter.Discovery(ctx)
	if err != nil {
		return err
	}
	logger.Info("Huawei authenticated landing page", "path", discovery.LandingPath)
	for _, page := range discovery.CounterPages {
		logger.Info("Huawei counter candidate", "path", page.Path, "fields", page.Fields, "structures", page.Structures, "references", page.References, "initClues", page.InitClues, "assignments", page.Assignments)
	}
	return nil
}
