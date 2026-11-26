package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	crawlerServiceWarmupTimeout  = 60 * time.Second
	crawlerServiceWarmupInterval = 5 * time.Second
	crawlerServiceHealthTimeout  = 10 * time.Second
	crawlerServiceWarmupTTL      = 10 * time.Minute
)

type crawlerHealthResult struct {
	index   int
	healthy bool
}

// WarmCrawlerServices probes the configured pool and caches responsive services.
func (r *Runner) WarmCrawlerServices(ctx context.Context) error {
	r.crawlerPoolMu.Lock()
	defer r.crawlerPoolMu.Unlock()

	if time.Now().Before(r.crawlerPoolWarmUntil) {
		return nil
	}

	warmCtx, cancel := context.WithTimeout(ctx, crawlerServiceWarmupTimeout)
	defer cancel()

	pending := append([]string(nil), r.config.CrawlerServiceURLs...)
	ready := make([]string, 0, len(pending))
	for len(pending) > 0 {
		healthy, err := ProbeCrawlerServices(warmCtx, r.httpClient, pending)
		readySet := make(map[string]struct{}, len(healthy))
		for _, serviceURL := range healthy {
			readySet[serviceURL] = struct{}{}
			ready = append(ready, serviceURL)
		}
		nextPending := pending[:0]
		for _, serviceURL := range pending {
			if _, isReady := readySet[serviceURL]; !isReady {
				nextPending = append(nextPending, serviceURL)
			}
		}
		pending = nextPending

		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(pending) == 0 || warmCtx.Err() != nil {
			break
		}
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("probe crawler services: %w", err)
		}
		if err := waitForCrawlerRetry(warmCtx, crawlerServiceWarmupInterval); err != nil {
			break
		}
	}

	r.readyCrawlerServiceURLs = ready
	warmTTL := crawlerServiceWarmupTTL
	if len(pending) > 0 {
		warmTTL = time.Minute
		if len(ready) == 0 {
			warmTTL = 30 * time.Second
		}
	}
	r.crawlerPoolWarmUntil = time.Now().Add(warmTTL)
	if len(pending) > 0 {
		r.logger.Warn(
			"some crawler services did not become ready; excluding them from rotation",
			"ready_count", len(ready),
			"unavailable_count", len(pending),
		)
	}
	if len(ready) == 0 {
		r.logger.Warn("no crawler services passed health checks; falling back to the configured URL pool")
	} else {
		r.logger.Info("crawler services warmed", "ready_count", len(ready))
	}
	return nil
}

// ProbeCrawlerServices checks each service's /health endpoint concurrently.
// It returns the URLs that responded with a successful HTTP status.
func ProbeCrawlerServices(
	ctx context.Context,
	client *http.Client,
	serviceURLs []string,
) ([]string, error) {
	results := make(chan crawlerHealthResult, len(serviceURLs))
	var probes sync.WaitGroup
	for index, serviceURL := range serviceURLs {
		probes.Add(1)
		go func(index int, serviceURL string) {
			defer probes.Done()
			probeCtx, cancel := context.WithTimeout(ctx, crawlerServiceHealthTimeout)
			defer cancel()

			endpoint := strings.TrimRight(serviceURL, "/") + "/health"
			request, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint, nil)
			if err != nil {
				results <- crawlerHealthResult{index: index}
				return
			}
			response, err := client.Do(request)
			if err != nil {
				results <- crawlerHealthResult{index: index}
				return
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			results <- crawlerHealthResult{
				index:   index,
				healthy: response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices,
			}
		}(index, serviceURL)
	}
	go func() {
		probes.Wait()
		close(results)
	}()

	healthy := make([]bool, len(serviceURLs))
	for result := range results {
		healthy[result.index] = result.healthy
	}
	ready := make([]string, 0, len(serviceURLs))
	for index, serviceURL := range serviceURLs {
		if healthy[index] {
			ready = append(ready, serviceURL)
		}
	}
	if err := ctx.Err(); err != nil {
		return ready, err
	}
	return ready, nil
}
