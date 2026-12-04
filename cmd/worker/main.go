package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/joho/godotenv"

	"website-crawler-worker/internal/worker"
)

func main() {
	backfillCrawlPages := flag.Bool(
		"backfill-crawl-pages",
		false,
		"upload legacy crawl page data to Backblaze B2 and exit",
	)
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Error("load crawler worker .env file", "error", err)
		os.Exit(2)
	}
	config, err := worker.LoadConfig(os.LookupEnv)
	if err != nil {
		logger.Error("invalid crawler worker configuration", "error", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner := worker.New(config, logger)
	var runErr error
	if *backfillCrawlPages {
		runErr = runner.BackfillCrawlPages(ctx)
	} else {
		runErr = runner.Run(ctx)
	}
	if err := runErr; err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("crawler worker stopped", "error", err)
		os.Exit(1)
	}
}
