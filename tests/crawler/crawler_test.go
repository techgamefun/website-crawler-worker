package crawler_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "website-crawler-worker/internal/crawler"
)

func testManager(t *testing.T, server *httptest.Server, maxPages, maxDepth, retries int) *Manager {
	t.Helper()
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        time.Second,
		MaxCrawlDuration:      10 * time.Second,
		MaxResponseBytes:      1 << 20,
		MaxPages:              maxPages,
		MaxDepth:              maxDepth,
		MaxQueue:              32,
		MaxRetries:            retries,
		RetryMaxDelay:         0,
		DomainDelay:           0,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1", "localhost"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func testManagerWithRenderer(
	t *testing.T,
	maxPages, maxDepth int,
	renderer Renderer,
) *Manager {
	t.Helper()
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        time.Second,
		MaxCrawlDuration:      10 * time.Second,
		MaxResponseBytes:      1 << 20,
		MaxPages:              maxPages,
		MaxDepth:              maxDepth,
		MaxQueue:              32,
		MaxRetries:            0,
		RetryMaxDelay:         0,
		DomainDelay:           0,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1", "localhost"},
	}, renderer)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

type countingRenderer struct {
	calls  atomic.Int32
	render func(rawURL string) FetchedPage
}

func (r *countingRenderer) Render(_ context.Context, rawURL, _ string) (FetchedPage, error) {
	r.calls.Add(1)
	return r.render(rawURL), nil
}

func TestCrawlExtractsAndDeduplicates(t *testing.T) {
	requestCounts := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCounts[r.URL.Path]++
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w, "User-agent: *\nAllow: /")
		case "/":
			fmt.Fprint(w, `<html><head><title>Example</title><meta name="description" content="Company description"><link rel="canonical" href="/canonical"></head><body><h1>Example Co</h1><a href="/about">About</a><a href="/about#team">Our story</a><a href="/contact">Contact</a><a href="/logo.png">Logo</a><a href="/video.mp4">Video</a><a href="https://linkedin.com/company/example">LinkedIn</a></body></html>`)
		case "/about":
			fmt.Fprint(w, `<html><body><h2>Our mission</h2><p>Our mission is to help customers.</p><a href="mailto:hello@example.com">Email us</a><a href="tel:+1 212 555 0100">Call</a></body></html>`)
		case "/contact":
			fmt.Fprint(w, `<html><body><h1>Contact</h1><p>hello@example.com</p></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	manager := testManager(t, server, 4, 1, 0)
	selector := "h1"
	result, err := manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: server.URL,
		Selectors:  map[string]string{"page_heading": selector},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Pages) != 3 {
		t.Fatalf("got %d pages, want 3: %#v", len(result.Pages), result.Pages)
	}
	if requestCounts["/about"] != 1 || requestCounts["/contact"] != 1 {
		t.Fatalf("duplicate pages were fetched: %#v", requestCounts)
	}
	if requestCounts["/logo.png"] != 0 || requestCounts["/video.mp4"] != 0 {
		t.Fatalf("crawler fetched non-HTML assets: %#v", requestCounts)
	}
	if result.Pages[0].Title != "Example" ||
		result.Pages[0].MetaDescription != "Company description" ||
		result.Pages[0].CanonicalURL != server.URL+"/canonical" {
		t.Fatalf("page metadata not extracted: %#v", result.Pages[0])
	}
	if len(result.Pages[0].Headings) != 1 || result.Pages[0].Headings[0] != "Example Co" {
		t.Fatalf("headings not extracted: %#v", result.Pages[0].Headings)
	}
	if result.Pages[0].Selected["page_heading"] != "Example Co" {
		t.Fatalf("configured CSS selector not applied: %#v", result.Pages[0].Selected)
	}
	if len(result.Emails) != 1 || result.Emails[0] != "hello@example.com" {
		t.Fatalf("emails not extracted: %#v", result.Emails)
	}
	if len(result.SocialLinks) != 1 || !strings.Contains(result.SocialLinks[0], "linkedin.com") {
		t.Fatalf("social links not extracted: %#v", result.SocialLinks)
	}
	if result.AboutPageURL == nil || !strings.HasSuffix(*result.AboutPageURL, "/about") {
		t.Fatalf("legacy about fields missing: %#v", result)
	}
	if result.RenderingMode != "http_only" {
		t.Fatalf("unexpected rendering mode %q", result.RenderingMode)
	}
}

func TestCrawlExtractsHomepageBlogAndServicePages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w, "User-agent: *\nAllow: /")
		case "/":
			fmt.Fprint(w, `<html><body><h1>Example homepage</h1>
				<a href="/about">About</a>
				<a href="/contact">Contact</a>
				<a href="/mission">Mission</a>
				<a href="/blog">Blog</a>
				<a href="/services">Services</a>
			</body></html>`)
		case "/about":
			fmt.Fprint(w, "<p>About the company.</p>")
		case "/contact":
			fmt.Fprint(w, "<p>Contact details.</p>")
		case "/mission":
			fmt.Fprint(w, "<p>Our mission.</p>")
		case "/blog":
			fmt.Fprint(w, "<p>Latest company updates.</p>")
		case "/services":
			fmt.Fprint(w, "<p>Our services.</p>")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	manager := testManager(t, server, 6, 1, 0)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}

	if result.HomePageURL == nil || *result.HomePageURL != server.URL+"/" ||
		result.HomeContent == nil || !strings.Contains(*result.HomeContent, "Example homepage") {
		t.Fatalf("homepage fields missing: %#v", result)
	}
	if result.BlogPageURL == nil || *result.BlogPageURL != server.URL+"/blog" ||
		result.BlogContent == nil || *result.BlogContent != "Latest company updates." {
		t.Fatalf("blog fields missing: %#v", result)
	}
	if result.ServicePageURL == nil || *result.ServicePageURL != server.URL+"/services" ||
		result.ServiceContent == nil || *result.ServiceContent != "Our services." {
		t.Fatalf("service fields missing: %#v", result)
	}
}

func TestCrawlRetriesTemporaryStatus(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if attempts.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body><h1>Available</h1></body></html>")
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 1)
	if _, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("got %d homepage attempts, want 2", got)
	}
}

func TestCrawlReportsChildHTTPFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path == "/broken" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><body><a href="/broken">Broken page</a></body></html>`)
	}))
	defer server.Close()

	manager := testManager(t, server, 2, 1, 0)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Pages) != 2 || result.Pages[1].StatusCode != http.StatusServiceUnavailable ||
		!strings.Contains(result.Pages[1].Error, "HTTP 503 (Service Unavailable)") {
		t.Fatalf("child HTTP failure was not represented: %#v", result.Pages)
	}
}

func TestCrawlReportsHomepageHTTPStatusInError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 0)
	_, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err == nil || !strings.Contains(err.Error(), "HTTP 403 (Forbidden)") {
		t.Fatalf("homepage HTTP failure did not preserve its status: %v", err)
	}
}

func TestCrawlDoesNotCheckRobotsForRedirects(t *testing.T) {
	var robotsHits atomic.Int32
	var blockedHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			robotsHits.Add(1)
			fmt.Fprintln(w, "User-agent: *\nDisallow: /blocked")
		case "/":
			http.Redirect(w, r, "/blocked", http.StatusFound)
		case "/blocked":
			blockedHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html><body>blocked</body></html>")
		}
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 0)
	if _, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if robotsHits.Load() != 0 {
		t.Fatalf("crawler requested robots.txt %d times", robotsHits.Load())
	}
	if blockedHits.Load() != 1 {
		t.Fatalf("crawler did not follow redirect despite robots disallow rule: %d hits", blockedHits.Load())
	}
}

func TestCrawlRejectsCrossSiteRedirect(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	targetURL := strings.Replace(target.URL, "127.0.0.1", "localhost", 1)

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.Redirect(w, r, targetURL, http.StatusFound)
	}))
	defer source.Close()

	manager := testManager(t, source, 1, 0, 0)
	_, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: source.URL})
	if err == nil {
		t.Fatal("expected cross-site redirect rejection")
	}
	if targetHits.Load() != 0 {
		t.Fatal("crawler contacted a cross-site redirect destination")
	}
}

func TestCrawlRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body>response is too large</body></html>")
	}))
	defer server.Close()
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        time.Second,
		MaxCrawlDuration:      5 * time.Second,
		MaxResponseBytes:      10,
		MaxPages:              1,
		MaxDepth:              0,
		MaxQueue:              8,
		MaxRetries:            0,
		RetryMaxDelay:         0,
		DomainDelay:           0,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err == nil {
		t.Fatal("expected response-size limit error")
	}
	if got := err.(interface{ HTTPStatus() int }).HTTPStatus(); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("got status %d, want 413", got)
	}
}

func TestCrawlContinuesWhenDiscoveredPageExceedsResponseSize(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/large" {
			fmt.Fprint(w, strings.Repeat("x", 1024))
			return
		}
		fmt.Fprint(w, `<html><body><h1>Homepage</h1><a href="/large">Large page</a></body></html>`)
	}))
	defer server.Close()

	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        time.Second,
		MaxCrawlDuration:      5 * time.Second,
		MaxResponseBytes:      128,
		MaxPages:              2,
		MaxDepth:              1,
		MaxQueue:              8,
		MaxRetries:            0,
		RetryMaxDelay:         0,
		DomainDelay:           0,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatalf("oversized discovered page failed the whole crawl: %v", err)
	}
	if len(result.Pages) != 2 || !strings.Contains(result.Pages[0].Text, "Homepage") {
		t.Fatalf("homepage result was not preserved: %#v", result.Pages)
	}
	if !strings.Contains(result.Pages[1].Error, "response exceeds the configured size limit") {
		t.Fatalf("oversized page failure was not recorded: %#v", result.Pages[1])
	}
}

type fakeRenderer struct{}

func (fakeRenderer) Render(_ context.Context, rawURL, _ string) (FetchedPage, error) {
	return FetchedPage{
		URL:         rawURL,
		StatusCode:  http.StatusOK,
		ContentType: "text/html",
		Body:        []byte(`<html><body><div id="root"></div><script src="/app.js"></script><h1>Rendered</h1></body></html>`),
	}, nil
}

type failingRenderer struct {
	err error
}

func (r failingRenderer) Render(context.Context, string, string) (FetchedPage, error) {
	return FetchedPage{}, r.err
}

func crawlWithRenderer(
	t *testing.T,
	renderer Renderer,
	requestTimeout,
	maxCrawlDuration time.Duration,
) error {
	t.Helper()
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        requestTimeout,
		MaxCrawlDuration:      maxCrawlDuration,
		MaxResponseBytes:      1 << 20,
		MaxPages:              1,
		MaxQueue:              8,
		MaxRetries:            0,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{},
	}, renderer)
	if err != nil {
		t.Fatal(err)
	}
	_, err = manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: "https://example.com/",
		RenderJS:   true,
	})
	return err
}

func TestRendererFetcherPreservesFailureCause(t *testing.T) {
	err := crawlWithRenderer(
		t,
		failingRenderer{err: errors.New("navigation failed: net::ERR_CONNECTION_RESET")},
		time.Second,
		10*time.Second,
	)
	var crawlErr *CrawlError
	if !errors.As(err, &crawlErr) {
		t.Fatalf("Crawl() returned %v, want a CrawlError", err)
	}
	if crawlErr.Status != http.StatusBadGateway {
		t.Fatalf("got status %d, want %d", crawlErr.Status, http.StatusBadGateway)
	}
	if !strings.Contains(err.Error(), "net::ERR_CONNECTION_RESET") {
		t.Fatalf("renderer cause was lost: %v", err)
	}
}

func TestRendererFetcherClassifiesRequestTimeout(t *testing.T) {
	timeoutErr := fmt.Errorf("render page: %w", context.DeadlineExceeded)
	err := crawlWithRenderer(
		t,
		failingRenderer{err: timeoutErr},
		20*time.Second,
		30*time.Second,
	)
	var crawlErr *CrawlError
	if !errors.As(err, &crawlErr) {
		t.Fatalf("Crawl() returned %v, want a CrawlError", err)
	}
	if crawlErr.Status != http.StatusGatewayTimeout {
		t.Fatalf("got status %d, want %d", crawlErr.Status, http.StatusGatewayTimeout)
	}
	if crawlErr.Code != "timeout" {
		t.Fatalf("got failure code %q, want timeout", crawlErr.Code)
	}
	if !strings.Contains(err.Error(), "browser rendering timed out after 20s") ||
		!strings.Contains(err.Error(), "render page: context deadline exceeded") {
		t.Fatalf("timeout detail was lost: %v", err)
	}
}

func TestRendererFetcherPreservesRendererCrawlError(t *testing.T) {
	renderErr := &CrawlError{
		Status: http.StatusRequestEntityTooLarge,
		Detail: "the rendered document exceeds the configured size limit.",
	}
	err := crawlWithRenderer(t, failingRenderer{err: renderErr}, time.Second, 10*time.Second)
	var crawlErr *CrawlError
	if !errors.As(err, &crawlErr) {
		t.Fatalf("got %v, want a CrawlError", err)
	}
	if crawlErr.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("got status %d, want %d", crawlErr.Status, http.StatusRequestEntityTooLarge)
	}
}

func TestCrawlUsesSeparateBrowserRendererWhenRequested(t *testing.T) {
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:   time.Second,
		MaxCrawlDuration: 5 * time.Second,
		MaxResponseBytes: 1 << 20,
		MaxPages:         1,
		MaxQueue:         8,
		MaxRetries:       0,
		RetryMaxDelay:    0,
		DomainDelay:      0,
		UserAgent:        "TestCrawler",
	}, fakeRenderer{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: "https://example.com",
		RenderJS:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.RenderingMode != "external_browser" || result.Pages[0].Headings[0] != "Rendered" {
		t.Fatalf("renderer output was not used: %#v", result)
	}
}

func TestCrawlUsesStaticFetchWithoutStartingBrowserForContentfulPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><body><h1>Static company</h1><p>This is enough useful static content for classification.</p></body></html>`)
	}))
	defer server.Close()

	renderer := &countingRenderer{
		render: func(rawURL string) FetchedPage {
			return FetchedPage{URL: rawURL, StatusCode: http.StatusOK, ContentType: "text/html", Body: []byte("<html><body>Browser</body></html>")}
		},
	}
	manager := testManagerWithRenderer(t, 1, 0, renderer)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if renderer.calls.Load() != 0 {
		t.Fatalf("browser was called %d times for a contentful static page", renderer.calls.Load())
	}
	if result.RenderingMode != "http_only" || result.Pages[0].RenderingMode != "http_only" {
		t.Fatalf("static page rendering mode = %q / %q", result.RenderingMode, result.Pages[0].RenderingMode)
	}
}

func TestCrawlFallsBackToBrowserForJavaScriptShell(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><body><div id="root"></div><script src="/app.js"></script></body></html>`)
	}))
	defer server.Close()

	renderer := &countingRenderer{
		render: func(rawURL string) FetchedPage {
			return FetchedPage{
				URL:         rawURL,
				StatusCode:  http.StatusOK,
				ContentType: "text/html",
				Body:        []byte("<html><body><h1>Rendered business content</h1><p>Loaded by JavaScript.</p></body></html>"),
			}
		},
	}
	manager := testManagerWithRenderer(t, 1, 0, renderer)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if renderer.calls.Load() != 1 {
		t.Fatalf("browser calls = %d, want one fallback", renderer.calls.Load())
	}
	if !strings.Contains(result.Pages[0].Text, "Rendered business content") ||
		result.Pages[0].RenderingMode != "external_browser" ||
		result.RenderingMode != "external_browser" {
		t.Fatalf("browser fallback was not used: %#v", result)
	}
}

func TestCrawlUsesMixedRenderingPerPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/about" {
			fmt.Fprint(w, `<html><body><div id="app"></div><script src="/about.js"></script></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body><h1>Company home</h1><p>Static content for the company homepage.</p><a href="/about">About</a></body></html>`)
	}))
	defer server.Close()

	renderer := &countingRenderer{
		render: func(rawURL string) FetchedPage {
			return FetchedPage{
				URL:         rawURL,
				StatusCode:  http.StatusOK,
				ContentType: "text/html",
				Body:        []byte("<html><body><h1>Dynamic About</h1><p>Rendered child page content.</p></body></html>"),
			}
		},
	}
	manager := testManagerWithRenderer(t, 2, 1, renderer)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if renderer.calls.Load() != 1 || len(result.Pages) != 2 {
		t.Fatalf("browser calls/pages = %d/%d, want 1/2", renderer.calls.Load(), len(result.Pages))
	}
	if result.Pages[0].RenderingMode != "http_only" ||
		result.Pages[1].RenderingMode != "external_browser" ||
		result.RenderingMode != "mixed" {
		t.Fatalf("per-page rendering modes incorrect: %#v", result)
	}
}

func TestCrawlRenderJSForcesBrowserWithoutStaticRequest(t *testing.T) {
	var staticRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		staticRequests.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><body><h1>Static</h1></body></html>`)
	}))
	defer server.Close()
	renderer := &countingRenderer{
		render: func(rawURL string) FetchedPage {
			return FetchedPage{
				URL:         rawURL,
				StatusCode:  http.StatusOK,
				ContentType: "text/html",
				Body:        []byte("<html><body><h1>Forced browser</h1></body></html>"),
			}
		},
	}
	manager := testManagerWithRenderer(t, 1, 0, renderer)
	result, err := manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: server.URL,
		RenderJS:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if staticRequests.Load() != 0 || renderer.calls.Load() != 1 {
		t.Fatalf("static/browser calls = %d/%d, want 0/1", staticRequests.Load(), renderer.calls.Load())
	}
	if result.Pages[0].RenderingMode != "external_browser" {
		t.Fatalf("forced rendering mode = %q", result.Pages[0].RenderingMode)
	}
}

func TestChromiumRendererExecutesJavaScript(t *testing.T) {
	executable := os.Getenv("CHROME_EXECUTABLE_PATH")
	if executable == "" {
		t.Skip("set CHROME_EXECUTABLE_PATH to run the embedded Chromium integration test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/data":
			time.Sleep(1200 * time.Millisecond)
			fmt.Fprint(w, "Rendered in Chromium")
			return
		case "/about-data":
			time.Sleep(1200 * time.Millisecond)
			fmt.Fprint(w, "Dynamic About")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>JavaScript site</title></head><body><div id="root"></div><script>
			const path = location.pathname;
			const dataURL = path === "/about" ? "/about-data" : "/data";
			fetch(dataURL).then(response => response.text()).then(text => {
				if (path === "/about") {
					document.getElementById("root").innerHTML = "<h1>" + text + "</h1><p>Rendered child page.</p>";
				} else {
					document.getElementById("root").innerHTML = "<h1>" + text + "</h1><p>Dynamic content loaded successfully from JavaScript.</p><a href='/about'>About</a>";
				}
			});
		</script></body></html>`)
	}))
	defer server.Close()

	options := Options{
		RequestTimeout:        10 * time.Second,
		MaxCrawlDuration:      15 * time.Second,
		MaxResponseBytes:      1 << 20,
		MaxPages:              2,
		MaxDepth:              1,
		MaxQueue:              8,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1", "localhost"},
	}
	renderer, err := NewChromiumRenderer(options, executable)
	if err != nil {
		t.Fatal(err)
	}
	defer renderer.Close()
	direct, err := renderer.Render(context.Background(), server.URL, "127.0.0.1")
	if err != nil {
		t.Fatalf("direct browser render failed: %v", err)
	}
	if !strings.Contains(string(direct.Body), "Rendered in Chromium") {
		t.Fatalf("JavaScript did not render: %s", direct.Body)
	}
	manager, err := NewManagerWithOptions(options, renderer)
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: server.URL,
		RenderJS:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.RenderingMode != "embedded_browser" ||
		!strings.Contains(result.Pages[0].Text, "Rendered in Chromium") ||
		result.Pages[0].Title != "JavaScript site" ||
		len(result.Pages) != 2 ||
		!strings.Contains(result.Pages[1].Text, "Dynamic About") {
		t.Fatalf("JavaScript-rendered content missing: %#v", result.Pages[0])
	}
}

func TestChromiumRendererDoesNotWaitForWindowLoad(t *testing.T) {
	executable := os.Getenv("CHROME_EXECUTABLE_PATH")
	if executable == "" {
		t.Skip("set CHROME_EXECUTABLE_PATH to run the embedded Chromium integration test")
	}

	stalledRequestStarted := make(chan struct{})
	releaseStalledRequest := make(chan struct{})
	var startStalledRequest sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow.png":
			startStalledRequest.Do(func() { close(stalledRequestStarted) })
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-releaseStalledRequest:
			}
			return
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><body><h1>Page content is ready</h1><img src="/slow.png"></body></html>`)
		}
	}))
	defer server.Close()
	defer close(releaseStalledRequest)

	options := Options{
		RequestTimeout:        8 * time.Second,
		MaxCrawlDuration:      10 * time.Second,
		MaxResponseBytes:      1 << 20,
		MaxPages:              1,
		MaxQueue:              8,
		UserAgent:             "TestCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1", "localhost"},
	}
	renderer, err := NewChromiumRenderer(options, executable)
	if err != nil {
		t.Fatal(err)
	}
	defer renderer.Close()

	started := time.Now()
	page, err := renderer.Render(context.Background(), server.URL, "127.0.0.1")
	if err != nil {
		t.Fatalf("render failed while a subresource was stalled: %v", err)
	}
	if elapsed := time.Since(started); elapsed >= 6*time.Second {
		t.Fatalf("render waited %s for the stalled subresource", elapsed)
	}
	if !strings.Contains(string(page.Body), "Page content is ready") {
		t.Fatalf("rendered document is missing: %s", page.Body)
	}
	select {
	case <-stalledRequestStarted:
	case <-time.After(time.Second):
		t.Fatal("the test page's stalled resource was not requested")
	}
}

func TestManagerBoundsActiveAndQueuedCrawls(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var rootHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if rootHits.Add(1) == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><body>ok</body></html>")
	}))
	defer server.Close()
	manager := testManager(t, server, 1, 0, 0)
	runCrawl := func() error {
		_, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
		return err
	}

	firstResult := make(chan error, 1)
	go func() { firstResult <- runCrawl() }()
	<-firstStarted
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	defer release()
	const contenders = 5
	ready := make(chan struct{}, contenders)
	start := make(chan struct{})
	results := make(chan error, contenders)
	for range contenders {
		go func() {
			ready <- struct{}{}
			<-start
			results <- runCrawl()
		}()
	}
	for range contenders {
		<-ready
	}
	close(start)
	for rejected := 0; rejected < contenders-1; rejected++ {
		select {
		case err := <-results:
			if err == nil || err.(interface{ HTTPStatus() int }).HTTPStatus() != http.StatusServiceUnavailable {
				t.Fatalf("contending crawl should be rejected with 503, got %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("bounded wait queue did not reject excess crawls")
		}
	}
	release()
	if err := <-firstResult; err != nil {
		t.Fatalf("first crawl failed: %v", err)
	}
	if err := <-results; err != nil {
		t.Fatalf("bounded queued crawl failed: %v", err)
	}
	if rootHits.Load() != 2 {
		t.Fatalf("got %d homepage requests, want 2", rootHits.Load())
	}
}

func TestCrawlIgnoresRobotsAndHonorsDepth(t *testing.T) {
	var robotsHits atomic.Int32
	var privatePathHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprintln(w, "User-agent: *\nDisallow: /private\nDisallow: /")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<a href="/private">private</a><a href="/public">public</a>`)
		case "/public":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<a href="/deeper">deeper</a>`)
		case "/private":
			privatePathHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html><body>private</body></html>")
		case "/deeper":
			fmt.Fprint(w, "deeper")
		}
	}))
	defer server.Close()

	manager := testManager(t, server, 3, 1, 0)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if robotsHits.Load() != 0 {
		t.Fatalf("crawler requested robots.txt %d times", robotsHits.Load())
	}
	if privatePathHits.Load() != 1 {
		t.Fatal("crawler did not fetch a robots-disallowed URL")
	}
	if len(result.Pages) != 3 {
		t.Fatalf("got %d pages, want homepage and two depth-1 pages", len(result.Pages))
	}
}

func TestCrawlRequiresBrowserForJavaScriptShell(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><body><div id="root"></div><script src="/app.js"></script></body></html>`)
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 0)
	_, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err == nil {
		t.Fatal("expected a JavaScript rendering requirement")
	}
	if got := err.(interface{ HTTPStatus() int }).HTTPStatus(); got != http.StatusNotImplemented {
		t.Fatalf("got status %d, want %d", got, http.StatusNotImplemented)
	}
}

func TestCrawlRejectsPrivateTargetsInProductionMode(t *testing.T) {
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:   time.Second,
		MaxCrawlDuration: 5 * time.Second,
		MaxResponseBytes: 1 << 20,
		MaxPages:         1,
		MaxQueue:         8,
		MaxRetries:       0,
		UserAgent:        "TestCrawler",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{
		"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.100.100.200",
		"192.0.2.1", "198.18.0.1", "[::1]", "[fd00::1]", "[fe80::1]",
		"[2001:db8::1]", "[64:ff9b::a00:1]",
	} {
		_, err := manager.Crawl(
			context.Background(),
			CrawlRequest{WebsiteURL: "http://" + host + "/"},
		)
		if err == nil {
			t.Errorf("expected a private-address rejection for %s", host)
			continue
		}
		if got := err.(interface{ HTTPStatus() int }).HTTPStatus(); got != http.StatusBadRequest {
			t.Errorf("got status %d for %s, want 400: %v", got, host, err)
		}
	}
}

func TestCrawlRejectsInvalidSelector(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	manager := testManager(t, server, 1, 0, 0)
	_, err := manager.Crawl(context.Background(), CrawlRequest{
		WebsiteURL: server.URL,
		Selectors:  map[string]string{"bad": "["},
	})
	if err == nil {
		t.Fatal("expected invalid selector error")
	}
	if got := err.(interface{ HTTPStatus() int }).HTTPStatus(); got != http.StatusUnprocessableEntity {
		t.Fatalf("got status %d, want %d", got, http.StatusUnprocessableEntity)
	}
}

func TestURLValidationRejectsUnsafeShapes(t *testing.T) {
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:   time.Second,
		MaxCrawlDuration: 5 * time.Second,
		MaxResponseBytes: 1 << 20,
		MaxPages:         1,
		MaxQueue:         8,
		UserAgent:        "TestCrawler",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"file:///etc/passwd",
		"ftp://example.com",
		"https://user:pass@example.com/",
		"http://example.com:8080/",
		"http://localhost/",
		"https://metadata.google.internal/",
	} {
		if _, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: raw}); err == nil {
			t.Errorf("expected %q to be rejected", raw)
		}
	}
}

func BenchmarkHTTPCrawl(b *testing.B) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><title>Benchmark</title></head><body><h1>Example</h1><a href="/about">About</a></body></html>`)
	}))
	defer server.Close()
	manager, err := NewManagerWithOptions(Options{
		RequestTimeout:        time.Second,
		MaxCrawlDuration:      5 * time.Second,
		MaxResponseBytes:      1 << 20,
		MaxPages:              1,
		MaxQueue:              8,
		MaxRetries:            0,
		RetryMaxDelay:         0,
		DomainDelay:           0,
		UserAgent:             "BenchmarkCrawler",
		AllowPrivateTestHosts: []string{"127.0.0.1"},
	}, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL}); err != nil {
			b.Fatal(err)
		}
	}
}
