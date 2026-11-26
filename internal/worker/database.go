package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openDatabase(ctx context.Context, connectionString string, maxConnections int) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(connectionString)
	if err != nil {
		return nil, fmt.Errorf("parse PostgreSQL connection configuration: %w", err)
	}
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	config.MaxConns = int32(maxConnections + 4)
	config.MinConns = 1
	config.MaxConnLifetime = 30 * time.Minute
	config.MaxConnIdleTime = 5 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL connection pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	return pool, nil
}

func claimCrawlJob(ctx context.Context, db *pgxpool.Pool, currentID string) (*claimedJob, error) {
	var result claimedJob
	err := db.QueryRow(ctx, `
		UPDATE website_crawl_jobs
		SET status = 'running', attempts = attempts + 1,
			started_at = now(), updated_at = now(), error = NULL
		WHERE id = $1 AND status = 'queued'
		RETURNING id::text, organization_id::text, created_by_user_id::text, attempts
	`, currentID).Scan(&result.id, &result.organizationID, &result.userID, &result.attempts)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim crawl job: %w", err)
	}
	if err := db.QueryRow(ctx,
		"SELECT website_url FROM website_crawl_jobs WHERE id = $1",
		currentID,
	).Scan(&result.websiteURL); err != nil {
		return nil, fmt.Errorf("load claimed crawl job: %w", err)
	}
	return &result, nil
}

func scheduleCrawlRetry(ctx context.Context, db *pgxpool.Pool, id, detail string) error {
	tag, err := db.Exec(ctx, `
		UPDATE website_crawl_jobs
		SET status = 'queued', error = $2, started_at = NULL,
			completed_at = NULL, updated_at = now()
		WHERE id = $1 AND status = 'running' AND attempts < 3
	`, id, detail)
	if err != nil {
		return fmt.Errorf("schedule crawl retry: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("crawl job could not be requeued")
	}
	return nil
}

func finishCrawlJob(ctx context.Context, db *pgxpool.Pool, id, status, detail string) error {
	var errorValue any
	if detail != "" {
		errorValue = detail
	}
	if _, err := db.Exec(ctx, `
		UPDATE website_crawl_jobs
		SET status = $2, error = $3, updated_at = now(), completed_at = now()
		WHERE id = $1
	`, id, status, errorValue); err != nil {
		return fmt.Errorf("finish crawl job: %w", err)
	}
	return nil
}

func recoverOneCrawlJob(ctx context.Context, db *pgxpool.Pool) (string, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin crawl job recovery: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawl_jobs SET status = 'failed',
			error = 'The worker stopped before this job could finish.',
			completed_at = now(), updated_at = now()
		WHERE status = 'running' AND updated_at < now() - interval '5 minutes'
			AND attempts >= 3
	`); err != nil {
		return "", fmt.Errorf("mark exhausted crawl jobs failed: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawl_jobs SET status = 'queued', started_at = NULL,
			error = 'Retrying after the worker stopped unexpectedly.',
			updated_at = now()
		WHERE status = 'running' AND updated_at < now() - interval '5 minutes'
			AND attempts < 3
	`); err != nil {
		return "", fmt.Errorf("requeue stale crawl jobs: %w", err)
	}
	var id string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM website_crawl_jobs
		WHERE status = 'queued' AND created_at < now() - interval '30 seconds'
		ORDER BY created_at LIMIT 1 FOR UPDATE SKIP LOCKED
	`).Scan(&id)
	if err == pgx.ErrNoRows {
		if err := tx.Commit(ctx); err != nil {
			return "", fmt.Errorf("commit crawl job recovery: %w", err)
		}
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find recoverable crawl job: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit crawl job recovery: %w", err)
	}
	return strings.ToLower(id), nil
}
