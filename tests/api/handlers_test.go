package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "website-crawler-worker/internal/api"
	"website-crawler-worker/internal/config"
	"website-crawler-worker/internal/crawler"
)

type testCrawlManager struct {
	called bool
	err    error
}

func (m *testCrawlManager) Crawl(_ context.Context, request crawler.CrawlRequest) (crawler.CrawlResult, error) {
	m.called = true
	return crawler.CrawlResult{
		WebsiteURL:    request.WebsiteURL,
		SiteType:      crawler.SiteTypeGeneric,
		Emails:        []string{},
		SocialLinks:   []string{},
		Phones:        []string{},
		CompanyLinks:  [][2]string{{"https://example.com", "Example"}},
		Pages:         []crawler.Page{},
		RenderingMode: "http_only",
	}, m.err
}

func TestHealthContract(t *testing.T) {
	manager := &testCrawlManager{}
	handler := Routes(manager, 600, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("got status %d, want %d", response.Code, http.StatusOK)
	}
	var body map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" {
		t.Fatalf("unexpected health response: %s", response.Body.String())
	}
}

func TestEmbeddedCrawlerServiceStartup(t *testing.T) {
	cfg, err := config.LoadWithLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	managers, err := crawler.NewManagerPool(cfg, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := managers.Close(); err != nil {
			t.Errorf("close crawler managers: %v", err)
		}
	}()

	server := httptest.NewServer(Routes(managers, cfg.RateLimitPerMin, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", response.StatusCode)
	}
}

func TestCrawlContractAndValidation(t *testing.T) {
	manager := &testCrawlManager{}
	handler := Routes(manager, 600, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(
		http.MethodPost,
		"/crawl",
		strings.NewReader(`{"website_url":"https://example.com"}`),
	))
	if response.Code != http.StatusOK {
		t.Fatalf("got status %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if !manager.called {
		t.Fatal("valid request did not reach crawler")
	}
	for _, field := range []string{
		`"website_url"`, `"about_page_url"`, `"about_content"`,
		`"contact_page_url"`, `"contact_content"`, `"goals_page_url"`,
		`"goals_content"`, `"emails"`, `"social_links"`, `"phones"`,
		`"company_links"`, `"site_type"`, `"website_topics"`,
	} {
		if !strings.Contains(response.Body.String(), field) {
			t.Errorf("legacy response field %s is missing", field)
		}
	}
	var responseShape struct {
		CompanyLinks [][]string `json:"company_links"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &responseShape); err != nil {
		t.Fatal(err)
	}
	if len(responseShape.CompanyLinks) != 1 || len(responseShape.CompanyLinks[0]) != 2 {
		t.Fatalf("legacy company_links tuple shape changed: %#v", responseShape.CompanyLinks)
	}
}

func TestCrawlMethodAndPayloadValidation(t *testing.T) {
	handler := Routes(&testCrawlManager{}, 600, slog.New(slog.NewTextHandler(io.Discard, nil)))
	methodResponse := httptest.NewRecorder()
	handler.ServeHTTP(methodResponse, httptest.NewRequest(http.MethodGet, "/crawl", nil))
	if methodResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("got status %d, want 405", methodResponse.Code)
	}
	if methodResponse.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("missing Allow header: %v", methodResponse.Header())
	}

	payloadResponse := httptest.NewRecorder()
	handler.ServeHTTP(payloadResponse, httptest.NewRequest(http.MethodPost, "/crawl", strings.NewReader(`{}`)))
	if payloadResponse.Code != http.StatusUnprocessableEntity {
		t.Fatalf("got status %d, want 422", payloadResponse.Code)
	}
}

func TestCrawlIncludesStructuredFailureCode(t *testing.T) {
	manager := &testCrawlManager{
		err: &crawler.CrawlError{
			Status: http.StatusBadGateway,
			Detail: "Crawler could not resolve the hostname.",
			Code:   "dns_resolution",
		},
	}
	handler := Routes(manager, 600, slog.New(slog.NewTextHandler(io.Discard, nil)))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(
		http.MethodPost,
		"/crawl",
		strings.NewReader(`{"website_url":"https://example.com"}`),
	))

	if response.Code != http.StatusBadGateway {
		t.Fatalf("got status %d, want 502", response.Code)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != "dns_resolution" {
		t.Fatalf("got failure code %q, want dns_resolution", body.Code)
	}
}

func TestSavedClassificationRoutesAreNotServedByCrawler(t *testing.T) {
	handler := Routes(&testCrawlManager{}, 600, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for _, path := range []string{"/classify-saved", "/classify-saved-batch"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("%s returned status %d, want 404", path, response.Code)
		}
	}
}

func TestCrawlRateLimit(t *testing.T) {
	handler := Routes(&testCrawlManager{}, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for i := 0; i < 3; i++ {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(
			http.MethodPost,
			"/crawl",
			strings.NewReader(`{"website_url":"https://example.com"}`),
		))
		if response.Code != http.StatusOK {
			t.Fatalf("burst request %d returned status %d", i+1, response.Code)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(
		http.MethodPost,
		"/crawl",
		strings.NewReader(`{"website_url":"https://example.com"}`),
	))
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("got status %d, want 429", response.Code)
	}
}
