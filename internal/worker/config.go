package worker

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	crawlerconfig "website-crawler-worker/internal/config"
)

type Config struct {
	DatabaseURL         string
	RedisRESTURL        string
	RedisRESTToken      string
	Crawler             crawlerconfig.Config
	B2S3Endpoint        string
	B2KeyID             string
	B2AppKey            string
	B2Region            string
	B2BucketName        string
	Concurrency         int
	CrawlJobConcurrency int
	PollInterval        time.Duration
	RecoveryInterval    time.Duration
	ExitWhenIdle        bool
	IdleExitInterval    time.Duration
	MaxJobsPerRun       int
}

type LookupEnv func(string) (string, bool)

func LoadConfig(lookup LookupEnv) (Config, error) {
	config := Config{
		Concurrency:         10,
		CrawlJobConcurrency: 5,
		PollInterval:        2 * time.Second,
		RecoveryInterval:    30 * time.Second,
		IdleExitInterval:    45 * time.Second,
	}
	config.DatabaseURL = env(lookup, "DATABASE_URL")
	config.RedisRESTURL = strings.TrimRight(env(lookup, "UPSTASH_REDIS_REST_URL"), "/")
	config.RedisRESTToken = env(lookup, "UPSTASH_REDIS_REST_TOKEN")
	config.B2S3Endpoint = strings.TrimRight(env(lookup, "B2_S3_ENDPOINT"), "/")
	config.B2KeyID = env(lookup, "B2_KEY_ID")
	config.B2AppKey = env(lookup, "B2_APP_KEY")
	config.B2Region = env(lookup, "B2_REGION")
	config.B2BucketName = env(lookup, "B2_BUCKET_NAME")

	crawlerConfig, err := crawlerconfig.LoadWithLookup(crawlerconfig.LookupEnv(lookup))
	if err != nil {
		return Config{}, err
	}
	config.Crawler = crawlerConfig

	if config.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	if config.B2S3Endpoint == "" || config.B2KeyID == "" || config.B2AppKey == "" ||
		config.B2Region == "" || config.B2BucketName == "" {
		return Config{}, fmt.Errorf("B2_S3_ENDPOINT, B2_KEY_ID, B2_APP_KEY, B2_REGION, and B2_BUCKET_NAME are required")
	}
	b2Endpoint, err := url.Parse(config.B2S3Endpoint)
	if err != nil || b2Endpoint.Scheme != "https" || b2Endpoint.Host == "" ||
		(b2Endpoint.Path != "" && b2Endpoint.Path != "/") ||
		b2Endpoint.RawQuery != "" || b2Endpoint.Fragment != "" {
		return Config{}, fmt.Errorf("B2_S3_ENDPOINT must be an absolute HTTPS endpoint without a path, query, or fragment")
	}
	databaseURL, err := url.Parse(config.DatabaseURL)
	if err != nil || (databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") || databaseURL.Host == "" {
		return Config{}, fmt.Errorf("DATABASE_URL must be an absolute PostgreSQL URL")
	}
	redisURL, err := url.Parse(config.RedisRESTURL)
	if config.RedisRESTToken == "" || err != nil ||
		(redisURL.Scheme != "https" && redisURL.Scheme != "http") || redisURL.Host == "" {
		return Config{}, fmt.Errorf("UPSTASH_REDIS_REST_URL and UPSTASH_REDIS_REST_TOKEN are required")
	}

	config.Concurrency, err = envInt(lookup, "WORKER_CONCURRENCY", config.Concurrency)
	if err != nil {
		return Config{}, err
	}
	config.CrawlJobConcurrency, err = envInt(lookup, "CRAWL_JOB_CONCURRENCY", config.CrawlJobConcurrency)
	if err != nil {
		return Config{}, err
	}
	config.PollInterval, err = envDuration(lookup, "WORKER_POLL_INTERVAL", config.PollInterval)
	if err != nil {
		return Config{}, err
	}
	config.RecoveryInterval, err = envDuration(lookup, "WORKER_RECOVERY_INTERVAL", config.RecoveryInterval)
	if err != nil {
		return Config{}, err
	}
	config.ExitWhenIdle, err = envBool(lookup, "WORKER_EXIT_WHEN_IDLE", false)
	if err != nil {
		return Config{}, err
	}
	config.IdleExitInterval, err = envDuration(lookup, "WORKER_IDLE_EXIT_INTERVAL", config.IdleExitInterval)
	if err != nil {
		return Config{}, err
	}
	config.MaxJobsPerRun, err = envInt(lookup, "WORKER_MAX_JOBS_PER_RUN", 0)
	if err != nil {
		return Config{}, err
	}
	if config.Concurrency < 1 || config.Concurrency > 50 {
		return Config{}, fmt.Errorf("WORKER_CONCURRENCY must be between 1 and 50")
	}
	if config.CrawlJobConcurrency < 1 || config.CrawlJobConcurrency > 10 {
		return Config{}, fmt.Errorf("CRAWL_JOB_CONCURRENCY must be between 1 and 10")
	}
	if config.PollInterval <= 0 || config.RecoveryInterval <= 0 {
		return Config{}, fmt.Errorf("worker intervals must be positive")
	}
	if config.IdleExitInterval <= 0 {
		return Config{}, fmt.Errorf("WORKER_IDLE_EXIT_INTERVAL must be positive")
	}
	if config.ExitWhenIdle && config.IdleExitInterval <= config.RecoveryInterval {
		return Config{}, fmt.Errorf("WORKER_IDLE_EXIT_INTERVAL must be longer than WORKER_RECOVERY_INTERVAL")
	}
	if config.MaxJobsPerRun < 0 || config.MaxJobsPerRun > 500 {
		return Config{}, fmt.Errorf("WORKER_MAX_JOBS_PER_RUN must be between 0 and 500")
	}
	if config.MaxJobsPerRun > 0 && !config.ExitWhenIdle {
		return Config{}, fmt.Errorf("WORKER_EXIT_WHEN_IDLE must be true when WORKER_MAX_JOBS_PER_RUN is set")
	}
	return config, nil
}

func env(lookup LookupEnv, key string) string {
	value, _ := lookup(key)
	return strings.TrimSpace(value)
}

func envInt(lookup LookupEnv, key string, fallback int) (int, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envDuration(lookup LookupEnv, key string, fallback time.Duration) (time.Duration, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration: %w", key, err)
	}
	return parsed, nil
}

func envBool(lookup LookupEnv, key string, fallback bool) (bool, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", key, err)
	}
	return parsed, nil
}
