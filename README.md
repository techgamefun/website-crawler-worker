# Website Crawler Worker

This is a standalone Go background-worker project dedicated to website crawl
jobs. It consumes `website-crawl:jobs` from Upstash Redis, claims and updates
`website_crawl_jobs` in PostgreSQL, calls the separate crawler HTTP service,
persists crawl and registry results, and queues post-crawl PageSpeed,
keyword-analysis, and Ahrefs jobs.

It does not consume PageSpeed, keyword, Ahrefs, HypeStat, campaign-email, or
Gmail queues. Those remain the responsibility of the existing
`background-worker` project.

## Configuration

- `DATABASE_URL`: PostgreSQL connection string used by the application.
- `UPSTASH_REDIS_REST_URL` and `UPSTASH_REDIS_REST_TOKEN`: credentials for the
  existing Upstash REST queue.
- `WEB_CRAWLER_SERVICE_URLS`: one or more comma-separated crawler HTTP service
  URLs. Entries may include `/health`.
- When a crawl job is claimed, the worker probes all configured services'
  `/health` endpoints concurrently, waiting up to 60 seconds for readiness.
  Responsive services are used in round-robin order; unavailable services are
  retried on later work. If none pass health checks, the worker falls back to
  the configured pool and existing crawl retries. Warm results are reused for
  up to 10 minutes when all services respond, or retried sooner for partial or
  failed pools. It does not ping services while the crawl queue is empty.
- `WORKER_CONCURRENCY`: overall worker goroutines (1–50, default 10).
- `CRAWL_JOB_CONCURRENCY`: maximum simultaneous crawls (1–10, default 5).
- `WORKER_POLL_INTERVAL`: wait between checks when the queue is empty (default
  2s). The worker checks immediately at startup and refills newly freed crawl
  capacity without waiting for this interval.
- `WORKER_RECOVERY_INTERVAL`: database recovery interval (default 30s).
- `WORKER_EXIT_WHEN_IDLE`: optionally stop polling after the queue has remained
  idle long enough; defaults to `false` for a long-running worker.
- `WORKER_IDLE_EXIT_INTERVAL`: idle duration before a bounded worker exits
  (default 45s; must exceed the recovery interval when idle-exit is enabled).
- `WORKER_MAX_JOBS_PER_RUN`: optional per-run job cap (0 means unlimited).

Copy `.env.example` for local development. The worker expects the application
database schema to be present; it does not run migrations.

## Run locally

```powershell
go test .\...
go vet .\...
go run .\cmd\worker
```

Automated tests are kept in the top-level `tests` directory and exercise the
worker through its exported package API.

## Deploy

Deploy this directory as its own long-running Background Worker service using
the included `Dockerfile`. Configure the database, Redis, and crawler-service
environment variables. Keep the existing `background-worker` service running
for its non-crawl queues. Both workers share the existing database and Redis,
but consume separate queues.

The included GitHub Actions workflow runs every 15 minutes and can also be
started manually. It uses graceful idle exit, processes at most 25 jobs per
run, and leaves any remaining jobs queued for the next run. Configure these
repository Actions secrets: `DATABASE_URL`, `UPSTASH_REDIS_REST_URL`,
`UPSTASH_REDIS_REST_TOKEN`, and `WEB_CRAWLER_SERVICE_URLS`.

GitHub discovers workflows only from the repository root's
`.github/workflows` directory. This workflow assumes this project directory is
the repository root; if it remains a subdirectory in a larger repository, move
the workflow to that repository's root and adjust its working-directory paths.
