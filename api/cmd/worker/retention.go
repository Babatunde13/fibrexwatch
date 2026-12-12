package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/local/mtn-fibrex/api/internal/store"
)

// retentionInterval is how often the long-running worker prunes old data.
const retentionInterval = 24 * time.Hour

// retentionCutoffs converts the configured retention periods into pruning cutoffs at now.
func retentionCutoffs(now time.Time, rawDays, reportDays int) store.RetentionCutoffs {
	return store.RetentionCutoffs{
		Raw:     now.AddDate(0, 0, -rawDays),
		Reports: now.AddDate(0, 0, -reportDays),
	}
}

// pruneRetainedData runs one retention pass and logs how many rows were deleted per table.
func pruneRetainedData(ctx context.Context, logger *slog.Logger, repository *store.Store, rawDays, reportDays int) error {
	result, err := repository.PruneRawData(ctx, retentionCutoffs(time.Now(), rawDays, reportDays))
	if err != nil {
		return err
	}
	logger.Info("pruned retained data",
		"total", result.Total(),
		"deviceReadings", result.DeviceReadings,
		"routerReadings", result.RouterReadings,
		"networkQualityReadings", result.NetworkQualityReadings,
		"collectorEvents", result.CollectorEvents,
		"collectionRequests", result.CollectionRequests,
		"routerScanRequests", result.RouterScanRequests,
		"generatedReports", result.GeneratedReports,
		"alerts", result.Alerts,
		"alertAcknowledgements", result.AlertAcknowledgements,
	)
	return nil
}

// runRetention prunes old data every retentionInterval until ctx is cancelled. A failed pass
// is logged and retried on the next tick rather than stopping the worker.
func runRetention(ctx context.Context, logger *slog.Logger, repository *store.Store, rawDays, reportDays int) {
	ticker := time.NewTicker(retentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := pruneRetainedData(ctx, logger, repository, rawDays, reportDays); err != nil && ctx.Err() == nil {
				logger.Error("prune retained data", "error", err)
			}
		}
	}
}
