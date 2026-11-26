package tests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	worker "website-crawler-worker/internal/worker"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (roundTripper roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper(request)
}

func TestProbeCrawlerServicesReturnsOnlyHealthyEndpoints(t *testing.T) {
	var healthyCalls, unhealthyCalls atomic.Int32
	healthy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		healthyCalls.Add(1)
		if request.URL.Path != "/health" {
			t.Errorf("health request path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer healthy.Close()
	unhealthy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		unhealthyCalls.Add(1)
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer unhealthy.Close()

	got, err := worker.ProbeCrawlerServices(
		context.Background(),
		&http.Client{Timeout: time.Second},
		[]string{healthy.URL, unhealthy.URL},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{healthy.URL}) {
		t.Fatalf("healthy crawler URLs = %#v, want only %q", got, healthy.URL)
	}
	if healthyCalls.Load() != 1 || unhealthyCalls.Load() != 1 {
		t.Fatalf("health probe counts = %d and %d, want one request each", healthyCalls.Load(), unhealthyCalls.Load())
	}
}

func TestProbeCrawlerServicesPingsEndpointsConcurrently(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce atomic.Bool
	releaseAll := func() {
		if releaseOnce.CompareAndSwap(false, true) {
			close(release)
		}
	}
	defer releaseAll()

	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-request.Context().Done():
			return
		}
		writer.WriteHeader(http.StatusOK)
	})
	first := httptest.NewServer(handler)
	defer first.Close()
	second := httptest.NewServer(handler)
	defer second.Close()

	type probeResult struct {
		urls []string
		err  error
	}
	done := make(chan probeResult, 1)
	go func() {
		urls, err := worker.ProbeCrawlerServices(
			context.Background(),
			&http.Client{Timeout: time.Second},
			[]string{first.URL, second.URL},
		)
		done <- probeResult{urls: urls, err: err}
	}()

	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			releaseAll()
			t.Fatal("health probes were not started concurrently")
		}
	}
	releaseAll()
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if len(result.urls) != 2 {
		t.Fatalf("healthy crawler URL count = %d, want 2", len(result.urls))
	}
}

func TestPostCrawlerRequestRetriesTransientStatuses(t *testing.T) {
	var requests []string
	statuses := []int{
		http.StatusServiceUnavailable,
		http.StatusBadGateway,
		http.StatusGatewayTimeout,
		http.StatusOK,
	}
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.URL.String())
		status := statuses[0]
		statuses = statuses[1:]
		return crawlerTestResponse(request, status), nil
	})}
	var delays []time.Duration

	response, err := worker.PostCrawlerRequestWithRetry(
		context.Background(),
		client,
		"https://crawler.example/crawl",
		[]byte(`{"website_url":"https://example.com"}`),
		func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || len(requests) != 4 {
		t.Fatalf("response status = %d, request count = %d; want 200 and 4 requests", response.StatusCode, len(requests))
	}
	for _, requestURL := range requests {
		if requestURL != "https://crawler.example/crawl" {
			t.Fatalf("request URL = %q, want same crawler URL on retries", requestURL)
		}
	}
	if want := []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second}; !reflect.DeepEqual(delays, want) {
		t.Fatalf("retry delays = %v, want %v", delays, want)
	}
}

func TestPostCrawlerRequestRetriesNetworkErrors(t *testing.T) {
	requestCount := 0
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		requestCount++
		if requestCount < 3 {
			return nil, errors.New("temporary connection error")
		}
		return crawlerTestResponse(request, http.StatusOK), nil
	})}
	var delays []time.Duration

	response, err := worker.PostCrawlerRequestWithRetry(
		context.Background(),
		client,
		"https://crawler.example/crawl",
		[]byte(`{}`),
		func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay)
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if requestCount != 3 {
		t.Fatalf("request count = %d, want 3", requestCount)
	}
	if want := []time.Duration{15 * time.Second, 30 * time.Second}; !reflect.DeepEqual(delays, want) {
		t.Fatalf("retry delays = %v, want %v", delays, want)
	}
}

func TestPostCrawlerRequestDoesNotRetryNonTransientStatus(t *testing.T) {
	requestCount := 0
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		requestCount++
		return crawlerTestResponse(request, http.StatusBadRequest), nil
	})}
	waitCalled := false

	response, err := worker.PostCrawlerRequestWithRetry(
		context.Background(),
		client,
		"https://crawler.example/crawl",
		[]byte(`{}`),
		func(context.Context, time.Duration) error {
			waitCalled = true
			return nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusBadRequest || requestCount != 1 || waitCalled {
		t.Fatalf("status=%d requests=%d waitCalled=%t; expected one non-retried 400", response.StatusCode, requestCount, waitCalled)
	}
}

func TestNormalizeWebsiteURL(t *testing.T) {
	gotURL, gotDomain, err := worker.NormalizeWebsiteURL("https://www.example.com/path?q=1")
	if err != nil {
		t.Fatal(err)
	}
	if gotURL != "https://example.com/" || gotDomain != "example.com" {
		t.Fatalf("normalized URL/domain = (%q, %q)", gotURL, gotDomain)
	}
	if _, _, err := worker.NormalizeWebsiteURL("file:///etc/passwd"); err == nil {
		t.Fatal("expected non-HTTP URL to be rejected")
	}
}

func crawlerTestResponse(request *http.Request, status int) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("test response")),
		Request:    request,
	}
}
