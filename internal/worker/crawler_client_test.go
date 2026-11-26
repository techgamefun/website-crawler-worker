package worker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (roundTripper roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTripper(request)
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

	response, err := postCrawlerRequestWithRetry(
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

	response, err := postCrawlerRequestWithRetry(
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

	response, err := postCrawlerRequestWithRetry(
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
	gotURL, gotDomain, err := normalizeWebsiteURL("https://www.example.com/path?q=1")
	if err != nil {
		t.Fatal(err)
	}
	if gotURL != "https://example.com/" || gotDomain != "example.com" {
		t.Fatalf("normalized URL/domain = (%q, %q)", gotURL, gotDomain)
	}
	if _, _, err := normalizeWebsiteURL("file:///etc/passwd"); err == nil {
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
