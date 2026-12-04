package tests

import (
	"strings"
	"testing"

	worker "website-crawler-worker/internal/worker"
)

func TestLoadConfigDefaultsAndConcurrency(t *testing.T) {
	values := baseConfig()
	values["WORKER_CONCURRENCY"] = "20"
	values["CRAWL_JOB_CONCURRENCY"] = "4"
	config, err := worker.LoadConfig(lookup(values))
	if err != nil {
		t.Fatal(err)
	}
	if config.Concurrency != 20 || config.CrawlJobConcurrency != 4 {
		t.Fatalf("concurrency = %d, crawl concurrency = %d", config.Concurrency, config.CrawlJobConcurrency)
	}
	if config.PollInterval.Seconds() != 2 || config.RecoveryInterval.Seconds() != 30 {
		t.Fatalf("unexpected worker intervals: poll=%s recovery=%s", config.PollInterval, config.RecoveryInterval)
	}
	if config.ExitWhenIdle || config.MaxJobsPerRun != 0 {
		t.Fatal("one-shot exit must be disabled by default")
	}
}

func TestLoadConfigEnablesBoundedScheduledRun(t *testing.T) {
	values := baseConfig()
	values["WORKER_EXIT_WHEN_IDLE"] = "true"
	values["WORKER_IDLE_EXIT_INTERVAL"] = "45s"
	values["WORKER_MAX_JOBS_PER_RUN"] = "25"
	config, err := worker.LoadConfig(lookup(values))
	if err != nil {
		t.Fatal(err)
	}
	if !config.ExitWhenIdle || config.IdleExitInterval.Seconds() != 45 || config.MaxJobsPerRun != 25 {
		t.Fatalf("unexpected scheduled-run configuration: %#v", config)
	}
}

func TestLoadConfigRequiresIdleIntervalToAllowRecovery(t *testing.T) {
	values := baseConfig()
	values["WORKER_EXIT_WHEN_IDLE"] = "true"
	values["WORKER_IDLE_EXIT_INTERVAL"] = "20s"
	_, err := worker.LoadConfig(lookup(values))
	if err == nil || !strings.Contains(err.Error(), "longer than WORKER_RECOVERY_INTERVAL") {
		t.Fatalf("expected idle interval validation error, got %v", err)
	}
}

func TestLoadConfigLoadsEmbeddedCrawlerOptions(t *testing.T) {
	values := baseConfig()
	values["CRAWL_MAX_PAGES"] = "8"
	values["CHROME_EXECUTABLE_PATH"] = "/usr/bin/chromium"
	config, err := worker.LoadConfig(lookup(values))
	if err != nil {
		t.Fatal(err)
	}
	if config.Crawler.MaxPages != 8 || config.Crawler.ChromeExecutable != "/usr/bin/chromium" {
		t.Fatalf("crawler config = %#v", config.Crawler)
	}
}

func TestLoadConfigRequiresB2Settings(t *testing.T) {
	values := baseConfig()
	delete(values, "B2_BUCKET_NAME")
	_, err := worker.LoadConfig(lookup(values))
	if err == nil || !strings.Contains(err.Error(), "B2_BUCKET_NAME") {
		t.Fatalf("expected missing B2 settings error, got %v", err)
	}
}

func TestLoadConfigRequiresSecureB2Endpoint(t *testing.T) {
	values := baseConfig()
	values["B2_S3_ENDPOINT"] = "http://s3.us-west-004.backblazeb2.com"
	_, err := worker.LoadConfig(lookup(values))
	if err == nil || !strings.Contains(err.Error(), "B2_S3_ENDPOINT") {
		t.Fatalf("expected invalid B2 endpoint error, got %v", err)
	}
}

func TestLoadConfigRejectsInvalidConcurrency(t *testing.T) {
	values := baseConfig()
	values["CRAWL_JOB_CONCURRENCY"] = "11"
	_, err := worker.LoadConfig(lookup(values))
	if err == nil || !strings.Contains(err.Error(), "CRAWL_JOB_CONCURRENCY") {
		t.Fatalf("expected crawl concurrency validation error, got %v", err)
	}
}

func TestLoadConfigRequiresIdleExitForJobLimit(t *testing.T) {
	values := baseConfig()
	values["WORKER_MAX_JOBS_PER_RUN"] = "25"
	_, err := worker.LoadConfig(lookup(values))
	if err == nil || !strings.Contains(err.Error(), "WORKER_EXIT_WHEN_IDLE") {
		t.Fatalf("expected idle-exit validation error, got %v", err)
	}
}

func lookup(values map[string]string) worker.LookupEnv {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func baseConfig() map[string]string {
	return map[string]string{
		"DATABASE_URL":             "postgres://worker:secret@db.example.test/app",
		"UPSTASH_REDIS_REST_URL":   "https://redis.example.test",
		"UPSTASH_REDIS_REST_TOKEN": "redis-token",
		"B2_S3_ENDPOINT":           "https://s3.us-west-004.backblazeb2.com",
		"B2_KEY_ID":                "b2-key-id",
		"B2_APP_KEY":               "b2-app-key",
		"B2_REGION":                "us-west-004",
		"B2_BUCKET_NAME":           "private-crawl-data",
	}
}
