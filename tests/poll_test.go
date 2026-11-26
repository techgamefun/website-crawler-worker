package tests

import (
	"context"
	"testing"
	"time"

	worker "website-crawler-worker/internal/worker"
)

func TestWaitForCrawlWorkReturnsImmediatelyWhenSlotFrees(t *testing.T) {
	slotFreed := make(chan struct{}, 1)
	slotFreed <- struct{}{}
	poll := make(chan time.Time)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if !worker.WaitForCrawlWork(ctx, slotFreed, poll) {
		t.Fatal("expected a freed crawl slot to wake the worker")
	}
}

func TestWaitForCrawlWorkReturnsOnPollWhenQueueMayBeEmpty(t *testing.T) {
	slotFreed := make(chan struct{})
	poll := make(chan time.Time, 1)
	poll <- time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if !worker.WaitForCrawlWork(ctx, slotFreed, poll) {
		t.Fatal("expected the periodic poll to wake the worker")
	}
}

func TestWaitForCrawlWorkStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if worker.WaitForCrawlWork(ctx, make(chan struct{}), make(chan time.Time)) {
		t.Fatal("expected cancellation to stop the wait")
	}
}
