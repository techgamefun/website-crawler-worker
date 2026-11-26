package tests

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	worker "website-crawler-worker/internal/worker"
)

func TestCrawlerServicePoolRoundRobins(t *testing.T) {
	runner := worker.New(worker.Config{
		CrawlerServiceURLs: []string{
			"https://crawler-one.example",
			"https://crawler-two.example",
		},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := []string{
		runner.NextCrawlerServiceURL(),
		runner.NextCrawlerServiceURL(),
		runner.NextCrawlerServiceURL(),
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

func TestWarmCrawlerServicesUsesResponsivePool(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/health" {
			t.Errorf("health request path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/health" {
			t.Errorf("health request path = %q", request.URL.Path)
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer second.Close()

	runner := worker.New(worker.Config{
		CrawlerServiceURLs: []string{first.URL, second.URL},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := runner.WarmCrawlerServices(ctx); err != nil {
		t.Fatal(err)
	}

	got := []string{
		runner.NextCrawlerServiceURL(),
		runner.NextCrawlerServiceURL(),
		runner.NextCrawlerServiceURL(),
	}
	want := []string{first.URL, second.URL, first.URL}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("warmed crawler URLs = %#v, want %#v", got, want)
	}
}
