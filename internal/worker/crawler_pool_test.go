package worker

import (
	"reflect"
	"testing"
	"time"
)

func TestCrawlerServicePoolRoundRobins(t *testing.T) {
	runner := &Runner{
		config: Config{
			CrawlerServiceURLs: []string{
				"https://crawler-one.example",
				"https://crawler-two.example",
			},
		},
	}
	got := []string{
		runner.nextCrawlerServiceURL(),
		runner.nextCrawlerServiceURL(),
		runner.nextCrawlerServiceURL(),
	}
	want := []string{
		"https://crawler-one.example",
		"https://crawler-two.example",
		"https://crawler-one.example",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("crawler URLs = %#v, want %#v", got, want)
	}
}

func TestCrawlSlotsRespectConfiguredLimit(t *testing.T) {
	runner := &Runner{crawlSlots: make(chan struct{}, 2)}
	if !runner.tryReserveCrawlSlot() || !runner.tryReserveCrawlSlot() {
		t.Fatal("expected to reserve both configured crawl slots")
	}
	if runner.tryReserveCrawlSlot() {
		t.Fatal("reserved more crawl slots than configured")
	}
	runner.releaseCrawlSlot()
	if !runner.tryReserveCrawlSlot() {
		t.Fatal("expected a released crawl slot to be available")
	}
}

func TestDispatchJobHonorsMaximumBatchSize(t *testing.T) {
	runner := &Runner{config: Config{MaxJobsPerRun: 1}}
	jobs := make(chan job, 2)
	current := job{queue: queue{key: crawlQueueKey}, id: "00000000-0000-0000-0000-000000000001"}
	if !runner.dispatchJob(t.Context(), jobs, current) {
		t.Fatal("expected first job to be dispatched")
	}
	if runner.dispatchJob(t.Context(), jobs, current) {
		t.Fatal("dispatched more jobs than the configured batch limit")
	}
	if got := runner.jobsDispatched.Load(); got != 1 {
		t.Fatalf("jobs dispatched = %d, want 1", got)
	}
	if got := runner.inFlight.Load(); got != 1 {
		t.Fatalf("in-flight jobs = %d, want 1", got)
	}
}

func TestIdleExitWaitsForInFlightJobs(t *testing.T) {
	runner := &Runner{config: Config{IdleExitInterval: time.Second}}
	runner.lastActivity.Store(time.Now().Add(-2 * time.Second).UnixNano())
	runner.inFlight.Store(1)
	if runner.isIdle() {
		t.Fatal("worker must not be idle while a job is in flight")
	}
	runner.inFlight.Store(0)
	if !runner.isIdle() {
		t.Fatal("worker should be idle after the interval with no in-flight jobs")
	}
}
