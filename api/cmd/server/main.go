package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/local/mtn-fibrex/api/internal/config"
	"github.com/local/mtn-fibrex/api/internal/httpapi"
	"github.com/local/mtn-fibrex/api/internal/store"
	"github.com/redis/go-redis/v9"
)

// writeTimeout bounds how long a handler may take before its response is lost.
const writeTimeout = 15 * time.Second

func main() {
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
	options, err := redisOptions(cfg.RedisURL)
	if err != nil {
		logger.Error("parse Redis URL", "error", err)
		os.Exit(1)
	}
	redisClient := redis.NewClient(options)
	defer redisClient.Close()
	if err := redisClient.Ping(ctx).Err(); err != nil {
		logger.Error("connect to Redis", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              cfg.APIAddress,
		Handler:           httpapi.New(logger, db, redisClient, cfg),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		logger.Info("API listening", "address", cfg.APIAddress)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("serve API", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown API", "error", err)
	}
}

// redisOptions parses url and bounds how long a command may wait for an unreachable Redis. The
// go-redis defaults retry for over a minute, so requests would hang past writeTimeout and the
// client would never see the 503.
func redisOptions(url string) (*redis.Options, error) {
	options, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	options.DialTimeout = 2 * time.Second
	options.DialerRetries = 1
	options.MaxRetries = 1
	return options, nil
}
