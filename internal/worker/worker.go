package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const crawlQueueKey = "website-crawl:jobs"

var jobIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type job struct {
	queue queue
	id    string
}

type queue struct {
	jobType string
	key     string
}

type claimedJob struct {
	id             string
	organizationID string
	userID         *string
	attempts       int
	websiteURL     string
}

type Runner struct {
	config                  Config
	logger                  *slog.Logger
	redis                   *redisREST
	httpClient              *http.Client
	database                *pgxpool.Pool
	crawlSlots              chan struct{}
	crawlSlotFreed          chan struct{}
	crawlerPoolMu           sync.Mutex
	readyCrawlerServiceURLs []string
	crawlerPoolWarmUntil    time.Time
	crawlerIndex            atomic.Uint64
	inFlight                atomic.Int32
	jobsDispatched          atomic.Int32
	lastActivity            atomic.Int64
}

func New(config Config, logger *slog.Logger) *Runner {
	return &Runner{
		config:         config,
		logger:         logger,
		redis:          newRedisREST(config.RedisRESTURL, config.RedisRESTToken),
		crawlSlotFreed: make(chan struct{}, 1),
		httpClient: &http.Client{
			Timeout: 90 * time.Second,
		},
	}
}

func (r *Runner) Run(ctx context.Context) error {
	database, err := openDatabase(ctx, r.config.DatabaseURL, r.config.Concurrency)
	if err != nil {
		return err
	}
	r.database = database
	r.crawlSlots = make(chan struct{}, r.config.CrawlJobConcurrency)
	defer database.Close()
	r.markActivity()
	pollCtx, stopPolling := context.WithCancel(ctx)

	jobs := make(chan job)
	var workers sync.WaitGroup
	for index := 0; index < r.config.Concurrency; index++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			r.consume(ctx, jobs)
		}()
	}
	var producers sync.WaitGroup
	producers.Add(1)
	go func() {
		defer producers.Done()
		r.runRecovery(pollCtx, jobs)
	}()

	r.logger.Info(
		"website crawler worker started",
		"concurrency", r.config.Concurrency,
		"crawl_job_concurrency", r.config.CrawlJobConcurrency,
		"crawler_service_count", len(r.config.CrawlerServiceURLs),
		"queue", crawlQueueKey,
	)
	ticker := time.NewTicker(r.config.PollInterval)
	defer ticker.Stop()
	defer func() {
		stopPolling()
		producers.Wait()
		close(jobs)
		workers.Wait()
	}()

	for {
		if r.config.ExitWhenIdle && r.atJobLimit() {
			r.logger.Info(
				"crawler worker batch limit reached",
				"jobs_dispatched", r.jobsDispatched.Load(),
				"in_flight", r.inFlight.Load(),
			)
			return nil
		}
		if !r.tryReserveCrawlSlot() {
			if !WaitForCrawlWork(ctx, r.crawlSlotFreed, ticker.C) {
				return ctx.Err()
			}
			continue
		}
		id, err := r.redis.pop(pollCtx, crawlQueueKey)
		if err != nil {
			r.releaseCrawlSlot()
			r.markActivity()
			r.logger.Error("could not poll crawl queue", "error", err)
			if !waitForNextCrawlPoll(ctx, ticker.C) {
				return ctx.Err()
			}
			continue
		}
		if id == "" {
			r.releaseCrawlSlot()
			if r.config.ExitWhenIdle && r.isIdle() {
				r.logger.Info("crawler worker queue idle", "jobs_dispatched", r.jobsDispatched.Load())
				return nil
			}
			if !WaitForCrawlWork(ctx, r.crawlSlotFreed, ticker.C) {
				return ctx.Err()
			}
			continue
		}
		if !jobIDPattern.MatchString(id) {
			r.releaseCrawlSlot()
			r.logger.Error("discarding invalid crawl job ID")
			continue
		}
		current := job{queue: queue{jobType: "crawl", key: crawlQueueKey}, id: id}
		if !r.dispatchJob(pollCtx, jobs, current) {
			r.releaseCrawlSlot()
			_ = r.redis.push(context.Background(), crawlQueueKey, id)
		}
	}
}

// WaitForCrawlWork waits for a freed crawl slot, the next poll tick, or cancellation.
func WaitForCrawlWork(ctx context.Context, slotFreed <-chan struct{}, poll <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case <-slotFreed:
		return true
	case <-poll:
		return true
	}
}

func waitForNextCrawlPoll(ctx context.Context, poll <-chan time.Time) bool {
	select {
	case <-ctx.Done():
		return false
	case <-poll:
		return true
	}
}

func (r *Runner) consume(ctx context.Context, jobs <-chan job) {
	for current := range jobs {
		err := r.process(ctx, current)
		r.releaseCrawlSlot()
		select {
		case r.crawlSlotFreed <- struct{}{}:
		default:
		}
		if err != nil {
			r.markActivity()
			r.logger.Error("crawl job dispatch failed; returning job to queue", "id", current.id, "error", err)
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-timer.C:
			case <-ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
			retryCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if pushErr := r.redis.push(retryCtx, current.queue.key, current.id); pushErr != nil {
				r.logger.Error("could not return crawl job to queue; database recovery remains available", "id", current.id, "error", pushErr)
			}
			cancel()
		}
		r.inFlight.Add(-1)
	}
}

func (r *Runner) process(ctx context.Context, current job) error {
	claimed, err := claimCrawlJob(ctx, r.database, current.id)
	if err != nil || claimed == nil {
		return err
	}
	err = r.processCrawl(ctx, current.id, *claimed)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var retryable *retryableCrawlError
	if errors.As(err, &retryable) && claimed.attempts < 3 {
		if retryErr := scheduleCrawlRetry(context.Background(), r.database, current.id, retryable.Error()); retryErr != nil {
			return fmt.Errorf("crawl failed (%v), and retry could not be scheduled: %w", err, retryErr)
		}
		if pushErr := r.redis.push(context.Background(), crawlQueueKey, current.id); pushErr != nil {
			r.logger.Error("crawl retry remains available for PostgreSQL recovery", "id", current.id, "error", pushErr)
		}
		r.markActivity()
		return nil
	}
	if finishErr := finishCrawlJob(context.Background(), r.database, current.id, "failed", err.Error()); finishErr != nil {
		return fmt.Errorf("crawl failed (%v), and failure status could not be saved: %w", err, finishErr)
	}
	r.logger.Error("crawl job failed", "id", current.id, "error", err)
	return nil
}

func (r *Runner) runRecovery(ctx context.Context, jobs chan<- job) {
	ticker := time.NewTicker(r.config.RecoveryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if r.config.ExitWhenIdle && r.atJobLimit() {
			return
		}
		if !r.tryReserveCrawlSlot() {
			continue
		}
		id, err := recoverOneCrawlJob(ctx, r.database)
		if err != nil {
			r.releaseCrawlSlot()
			r.markActivity()
			r.logger.Error("crawl job recovery request failed", "error", err)
			continue
		}
		if id == "" {
			r.releaseCrawlSlot()
			continue
		}
		current := job{queue: queue{jobType: "crawl", key: crawlQueueKey}, id: id}
		if !r.dispatchJob(ctx, jobs, current) {
			r.releaseCrawlSlot()
		}
	}
}

func (r *Runner) dispatchJob(ctx context.Context, jobs chan<- job, current job) bool {
	if limit := r.config.MaxJobsPerRun; limit > 0 {
		for {
			dispatched := r.jobsDispatched.Load()
			if int(dispatched) >= limit {
				return false
			}
			if r.jobsDispatched.CompareAndSwap(dispatched, dispatched+1) {
				break
			}
		}
	} else {
		r.jobsDispatched.Add(1)
	}
	r.inFlight.Add(1)
	r.markActivity()
	select {
	case jobs <- current:
		return true
	case <-ctx.Done():
		r.inFlight.Add(-1)
		r.jobsDispatched.Add(-1)
		return false
	}
}

func (r *Runner) atJobLimit() bool {
	return r.config.MaxJobsPerRun > 0 && int(r.jobsDispatched.Load()) >= r.config.MaxJobsPerRun
}

func (r *Runner) isIdle() bool {
	if r.inFlight.Load() != 0 {
		return false
	}
	lastActivity := time.Unix(0, r.lastActivity.Load())
	return time.Since(lastActivity) >= r.config.IdleExitInterval
}

func (r *Runner) markActivity() {
	r.lastActivity.Store(time.Now().UnixNano())
}

func (r *Runner) tryReserveCrawlSlot() bool {
	select {
	case r.crawlSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (r *Runner) releaseCrawlSlot() {
	<-r.crawlSlots
}

// NextCrawlerServiceURL returns the next configured crawler endpoint in round-robin order.
func (r *Runner) NextCrawlerServiceURL() string {
	r.crawlerPoolMu.Lock()
	urls := r.readyCrawlerServiceURLs
	if len(urls) == 0 {
		urls = r.config.CrawlerServiceURLs
	}
	r.crawlerPoolMu.Unlock()
	next := r.crawlerIndex.Add(1) - 1
	return urls[next%uint64(len(urls))]
}
