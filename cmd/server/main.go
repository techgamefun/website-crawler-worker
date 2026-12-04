package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"website-crawler-worker/internal/api"
	"website-crawler-worker/internal/config"
	"website-crawler-worker/internal/crawler"
	"website-crawler-worker/internal/serverutil"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Error("load crawler service .env file", "error", err)
		os.Exit(2)
	}
	if os.Getenv("GOMEMLIMIT") == "" {
		logger.Warn("GOMEMLIMIT is unset; configure and measure it for the target deployment")
	} else {
		logger.Info("Go memory limit configured", "value", os.Getenv("GOMEMLIMIT"))
	}
	debug.SetGCPercent(100)
	if os.Getenv("GOMAXPROCS") == "" {
		runtime.GOMAXPROCS(1)
	}

	cfg, err := config.Load()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	poolSize, err := serviceConcurrency()
	if err != nil {
		logger.Error("invalid crawler concurrency", "error", err)
		os.Exit(2)
	}
	managers, err := crawler.NewManagerPool(cfg, poolSize)
	if err != nil {
		logger.Error("initialize crawler", "error", err)
		os.Exit(2)
	}
	defer func() {
		if err := managers.Close(); err != nil {
			logger.Error("close embedded browser managers", "error", err)
		}
	}()
	server := &http.Server{
		Addr:              cfg.Address,
		Handler:           api.Routes(managers, cfg.RateLimitPerMin, logger),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      cfg.MaxCrawlDuration + 10*time.Second,
		IdleTimeout:       30 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		logger.Info("crawler HTTP server starting", "address", cfg.Address)
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		if err := serverutil.Shutdown(server, 15*time.Second); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
		}
		logger.Info("crawler HTTP server stopped")
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("crawler HTTP server failed", "error", err)
			os.Exit(1)
		}
	}

}

func serviceConcurrency() (int, error) {
	value := os.Getenv("CRAWL_SERVICE_CONCURRENCY")
	if value == "" {
		return 1, nil
	}
	concurrency, err := strconv.Atoi(value)
	if err != nil || concurrency < 1 || concurrency > 10 {
		return 0, errors.New("CRAWL_SERVICE_CONCURRENCY must be an integer between 1 and 10")
	}
	return concurrency, nil
}
