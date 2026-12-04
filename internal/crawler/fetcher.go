package crawler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	maxRedirects = 5
	retryable429 = 429
)

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

type pageFetcher interface {
	Fetch(context.Context, string, string) (FetchedPage, error)
}

type httpFetcher struct {
	client           *http.Client
	timeout          time.Duration
	maxResponseBytes int64
	maxRetries       int
	retryMaxDelay    time.Duration
	domainDelay      time.Duration
	userAgent        string
	testHosts        map[string]struct{}
}

func newHTTPFetcher(opts Options) *httpFetcher {
	dialer := &safeDialer{
		dialer:    &net.Dialer{Timeout: opts.RequestTimeout, KeepAlive: 30 * time.Second},
		testHosts: make(map[string]struct{}, len(opts.AllowPrivateTestHosts)),
	}
	for _, host := range opts.AllowPrivateTestHosts {
		dialer.testHosts[strings.ToLower(strings.TrimSuffix(host, "."))] = struct{}{}
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: opts.RequestTimeout,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   1,
		MaxConnsPerHost:       1,
		Proxy:                 nil,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   opts.RequestTimeout,
	}
	return &httpFetcher{
		client:           client,
		timeout:          opts.RequestTimeout,
		maxResponseBytes: opts.MaxResponseBytes,
		maxRetries:       opts.MaxRetries,
		retryMaxDelay:    opts.RetryMaxDelay,
		domainDelay:      opts.DomainDelay,
		userAgent:        opts.UserAgent,
		testHosts:        dialer.testHosts,
	}
}

func (f *httpFetcher) Fetch(ctx context.Context, rawURL, siteHost string) (FetchedPage, error) {
	parsed, err := parseURLForCrawl(rawURL, f.testHosts)
	if err != nil {
		return FetchedPage{}, badURL()
	}
	if !sameSite(parsed.Hostname(), siteHost) {
		return FetchedPage{}, pageError(rawURL, "the page is outside the crawl site.", http.StatusBadGateway)
	}

	for attempt := 0; ; attempt++ {
		requestCtx, cancel := context.WithTimeout(ctx, f.timeout)
		req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
		if err != nil {
			cancel()
			return FetchedPage{}, pageError(rawURL, "the request could not be created.", http.StatusBadRequest)
		}
		req.Header.Set("User-Agent", f.userAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")

		client := *f.client
		client.CheckRedirect = func(redirect *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			if len(via) == 0 || !sameSite(redirect.URL.Hostname(), siteHost) {
				return errors.New("redirect destination is outside the crawl site")
			}
			if _, err := normalizedHTTPURL(redirect.URL, f.testHosts); err != nil {
				return errors.New("redirect destination is not allowed")
			}
			if err := waitContext(redirect.Context(), f.domainDelay); err != nil {
				return err
			}
			return nil
		}
		response, requestErr := client.Do(req)
		if requestErr != nil {
			cancel()
			if ctx.Err() != nil {
				return FetchedPage{}, ctx.Err()
			}
			var netErr net.Error
			if errors.As(requestErr, &netErr) && netErr.Timeout() {
				return FetchedPage{}, pageErrorWithCode(
					rawURL,
					"the request timed out.",
					http.StatusGatewayTimeout,
					"timeout",
				)
			}
			var dnsErr *net.DNSError
			if errors.As(requestErr, &dnsErr) && dnsErr.IsNotFound {
				return FetchedPage{}, pageErrorWithCode(
					rawURL,
					"the hostname could not be resolved.",
					http.StatusBadGateway,
					"dns_resolution",
				)
			}
			if errors.Is(requestErr, syscall.ECONNREFUSED) {
				return FetchedPage{}, pageErrorWithCode(
					rawURL,
					"the connection was refused.",
					http.StatusBadGateway,
					"connection_refused",
				)
			}
			if strings.Contains(requestErr.Error(), "redirect destination") ||
				strings.Contains(requestErr.Error(), "too many redirects") {
				return FetchedPage{}, pageError(rawURL, "a redirect destination was rejected.", http.StatusBadGateway)
			}
			if strings.Contains(requestErr.Error(), "non-public") {
				return FetchedPage{}, pageError(rawURL, "the hostname resolved to a non-public address.", http.StatusBadRequest)
			}
			return FetchedPage{}, pageError(rawURL, "the network request failed.", http.StatusBadGateway)
		}

		if isRetryableStatus(response.StatusCode) && attempt < f.maxRetries {
			delay, shouldRetry := retryDelay(response.Header.Get("Retry-After"), attempt, f.retryMaxDelay)
			if !shouldRetry {
				result := FetchedPage{
					URL:         response.Request.URL.String(),
					StatusCode:  response.StatusCode,
					ContentType: response.Header.Get("Content-Type"),
				}
				_ = response.Body.Close()
				cancel()
				return result, nil
			}
			_ = response.Body.Close()
			cancel()
			if err := waitContext(ctx, delay); err != nil {
				return FetchedPage{}, err
			}
			continue
		}

		contentType := response.Header.Get("Content-Type")
		if contentType != "" &&
			!strings.Contains(strings.ToLower(contentType), "text/html") &&
			!strings.Contains(strings.ToLower(contentType), "application/xhtml+xml") {
			result := FetchedPage{
				URL:         response.Request.URL.String(),
				StatusCode:  response.StatusCode,
				ContentType: contentType,
			}
			_ = response.Body.Close()
			cancel()
			return result, nil
		}

		body, readErr := readLimited(response.Body, response.ContentLength, f.maxResponseBytes)
		responseStatus := response.StatusCode
		finalURL := response.Request.URL.String()
		_ = response.Body.Close()
		cancel()
		if readErr != nil {
			if errors.Is(readErr, errResponseTooLarge) {
				return FetchedPage{}, pageError(rawURL, "the response exceeds the configured size limit.", http.StatusRequestEntityTooLarge)
			}
			return FetchedPage{}, pageError(rawURL, "the response could not be read.", http.StatusBadGateway)
		}
		return FetchedPage{
			URL:         finalURL,
			StatusCode:  responseStatus,
			ContentType: contentType,
			Body:        body,
		}, nil
	}
}

var errResponseTooLarge = errors.New("response body exceeds size limit")

func readLimited(body io.Reader, contentLength, maxBytes int64) ([]byte, error) {
	if contentLength > maxBytes {
		return nil, errResponseTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errResponseTooLarge
	}
	return data, nil
}

func isRetryableStatus(status int) bool {
	return status == retryable429 || status == http.StatusInternalServerError ||
		status == http.StatusBadGateway || status == http.StatusServiceUnavailable ||
		status == http.StatusGatewayTimeout
}

func retryDelay(retryAfter string, attempt int, maximum time.Duration) (time.Duration, bool) {
	fallback := 500 * time.Millisecond * time.Duration(1<<attempt)
	if fallback > maximum {
		fallback = maximum
	}
	retryAfter = strings.TrimSpace(retryAfter)
	if retryAfter == "" {
		return fallback, true
	}
	if seconds, err := strconv.ParseFloat(retryAfter, 64); err == nil {
		if seconds < 0 {
			return fallback, true
		}
		if seconds > maximum.Seconds() {
			return 0, false
		}
		return time.Duration(seconds * float64(time.Second)), true
	}
	if retryTime, err := http.ParseTime(retryAfter); err == nil {
		delay := time.Until(retryTime)
		if delay < 0 {
			return 0, true
		}
		if delay <= maximum {
			return delay, true
		}
		return 0, false
	}
	return fallback, true
}

func waitContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type safeDialer struct {
	dialer    *net.Dialer
	testHosts map[string]struct{}
}

func (d *safeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid destination: %w", err)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if _, ok := d.testHosts[host]; ok {
		return d.dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
	}
	if blockedHostname(host) {
		return nil, errors.New("non-public hostname is blocked")
	}

	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		ip = ip.Unmap()
		if !isPublicAddress(ip) {
			return nil, errors.New("non-public IP address is blocked")
		}
		return d.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("hostname resolution failed: %w", err)
	}
	if len(addresses) == 0 {
		return nil, errors.New("hostname resolved to no addresses")
	}
	for _, ip := range addresses {
		if !isPublicAddress(ip.Unmap()) {
			return nil, errors.New("hostname resolved to a non-public address")
		}
	}

	var lastErr error
	for _, ip := range addresses {
		conn, dialErr := d.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errors.New("no public address could be reached")
	}
	return nil, lastErr
}

func isPublicAddress(ip netip.Addr) bool {
	if !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate() &&
		!ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsUnspecified() && !ip.IsMulticast()
}

func blockedHostname(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || host == "metadata" ||
		host == "metadata.google.internal" || host == "metadata.azure.internal" ||
		host == "instance-data.ec2.internal" {
		return true
	}
	return strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".lan") ||
		strings.HasSuffix(host, ".home") ||
		strings.HasSuffix(host, ".test") ||
		strings.HasSuffix(host, ".example") ||
		strings.HasSuffix(host, ".invalid") ||
		strings.HasSuffix(host, ".onion") ||
		host == "local" || host == "test" || host == "example" || host == "invalid"
}

func normalizedHTTPURL(parsed *url.URL, testHosts map[string]struct{}) (*url.URL, error) {
	if parsed == nil || parsed.User != nil || parsed.Hostname() == "" {
		return nil, badURL()
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, badURL()
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if blockedHostname(host) {
		if _, ok := testHosts[host]; !ok {
			return nil, badURL()
		}
	}
	port := parsed.Port()
	if port != "" {
		portNumber, err := strconv.Atoi(port)
		if err != nil {
			return nil, badURL()
		}
		isTestHost := false
		_, isTestHost = testHosts[host]
		if !isTestHost && ((parsed.Scheme == "http" && portNumber != 80) ||
			(parsed.Scheme == "https" && portNumber != 443)) {
			return nil, badURL()
		}
	}
	clone := *parsed
	clone.Host = host
	if strings.Contains(host, ":") {
		clone.Host = "[" + host + "]"
	}
	if port != "" {
		clone.Host = net.JoinHostPort(host, port)
	}
	if clone.Path == "" {
		clone.Path = "/"
	}
	clone.Fragment = ""
	clone.RawFragment = ""
	return &clone, nil
}

func parseURL(rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}
	return normalizedHTTPURL(parsed, nil)
}

func parseURLForCrawl(rawURL string, testHosts map[string]struct{}) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}
	return normalizedHTTPURL(parsed, testHosts)
}

func sameSite(candidateHost, siteHost string) bool {
	normalize := func(host string) string {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if strings.HasPrefix(host, "www.") {
			return strings.TrimPrefix(host, "www.")
		}
		return host
	}
	return candidateHost != "" && normalize(candidateHost) == normalize(siteHost)
}

func canonicalURL(parsed *url.URL) string {
	clone := *parsed
	clone.Fragment = ""
	clone.RawFragment = ""
	if (clone.Scheme == "http" && clone.Port() == "80") ||
		(clone.Scheme == "https" && clone.Port() == "443") {
		clone.Host = clone.Hostname()
		if strings.Contains(clone.Host, ":") {
			clone.Host = "[" + clone.Host + "]"
		}
	}
	if clone.Path == "" {
		clone.Path = "/"
	}
	return clone.String()
}
