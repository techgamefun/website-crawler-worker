# Website Crawler Worker

This standalone Go project contains the website crawler engine, its optional
HTTP API, and the background worker. The worker consumes
`website-crawl:jobs` from Upstash Redis, claims and updates
`website_crawl_jobs` in PostgreSQL, crawls in-process, persists crawl and
registry results, and queues post-crawl PageSpeed, keyword-analysis, and Ahrefs
jobs.

It does not consume PageSpeed, keyword, Ahrefs, HypeStat, campaign-email, or
Gmail queues. Those remain the responsibility of the existing
`background-worker` project.

## Configuration

- `DATABASE_URL`: PostgreSQL connection string used by the application.
- `UPSTASH_REDIS_REST_URL` and `UPSTASH_REDIS_REST_TOKEN`: credentials for the
  existing Upstash REST queue.
- `B2_S3_ENDPOINT`, `B2_KEY_ID`, `B2_APP_KEY`, `B2_REGION`, and
  `B2_BUCKET_NAME`: Backblaze B2 S3-compatible endpoint, application key
  credentials, bucket region, and private bucket name. The key must permit
  writing and deleting objects in that bucket. Each full page result is
  gzip-compressed and stored under `website-crawls/{organization}/{crawl}/`;
  PostgreSQL keeps the object key and operational/registry metadata, not a
  second copy of the crawl payload.
- `CHROME_EXECUTABLE_PATH`: optional path to Chromium/Chrome. The Docker image
  provides Chromium at `/usr/bin/chromium`.
- `HTTP_ADDR` overrides the listener address; otherwise the HTTP command uses
  the platform `PORT` value, defaulting to `:8001`.
- `CRAWL_SERVICE_CONCURRENCY`: simultaneous HTTP API crawls (1–10, default 1).
- `CRAWL_MAX_PAGES`, `CRAWL_MAX_DEPTH`, and other `CRAWL_*` settings configure
  the embedded crawler and preserve its request, response-size, and rate
  limits.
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
database schema to be present; it does not run migrations. Apply only the
`ca31d8f6b204` Alembic migration first so
`website_crawls.page_data_object_key` exists. Do not apply Alembic head yet:
the following migration drops the legacy PostgreSQL crawl-payload columns and
must wait until after backfill.

After applying the migration, run `go run .\cmd\worker --backfill-crawl-pages`
once to upload existing per-page data and compact its PostgreSQL metadata.
The operation is resumable: records are updated only after their B2 upload
succeeds. It uses the same environment variables as the worker.
After verifying that every crawl has a schema-version 3 B2 object, apply the
remaining Alembic migration(s), then deploy the API and both other workers with
the same B2 configuration.

## Run locally

```powershell
go test .\...
go vet .\...
go run .\cmd\worker
# Or run the synchronous HTTP API locally:
go run .\cmd\server
```

Automated tests are kept in the top-level `tests` directory and exercise the
worker through its exported package API.

## Deploy

Deploy this directory as its own long-running Background Worker service using
the included `Dockerfile`. Configure the database, Redis, and B2 environment
variables. Keep the B2 bucket private. Keep the existing
`background-worker` service running for its non-crawl queues. Both workers
share the existing database and Redis, but consume separate queues.

For external clients that need synchronous crawling, the same image can also
run as a web service with the command
`/usr/local/bin/website-crawler-service`. This serves `/health` and `/crawl`
using the same embedded crawler package. The Agent's discovery workflow uses
the crawl queue instead of this synchronous API. Queue jobs run the crawler
directly in the background worker.

The included GitHub Actions workflow runs every 15 minutes and can also be
started manually. It uses graceful idle exit, processes at most 25 jobs per
run, and leaves any remaining jobs queued for the next run. Configure these
repository Actions secrets: `DATABASE_URL`, `UPSTASH_REDIS_REST_URL`,
`UPSTASH_REDIS_REST_TOKEN`, `B2_S3_ENDPOINT`, `B2_KEY_ID`, `B2_APP_KEY`,
`B2_REGION`, and `B2_BUCKET_NAME`.

GitHub discovers workflows only from the repository root's
`.github/workflows` directory. This workflow assumes this project directory is
the repository root; if it remains a subdirectory in a larger repository, move
the workflow to that repository's root and adjust its working-directory paths.
