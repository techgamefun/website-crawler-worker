package crawler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
)

var categoryTerms = map[string][]string{
	"about":   {"about", "who-we-are", "our-story", "company"},
	"blog":    {"blog", "news", "articles"},
	"contact": {"contact", "get-in-touch", "reach-us"},
	"goals":   {"mission", "vision", "purpose", "goal", "values", "objectives"},
	"service": {"service", "services", "solutions", "products"},
}

type crawlEntry struct {
	url   string
	depth int
}

type rendererFetcher struct {
	renderer       Renderer
	requestTimeout time.Duration
	maxBytes       int64
	testHosts      map[string]struct{}
}

func (f rendererFetcher) Fetch(ctx context.Context, rawURL, siteHost string) (FetchedPage, error) {
	page, err := f.renderer.Render(ctx, rawURL, siteHost)
	if err != nil {
		if ctx.Err() != nil {
			return FetchedPage{}, ctx.Err()
		}
		var crawlErr *CrawlError
		if errors.As(err, &crawlErr) {
			return FetchedPage{}, err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			detail := fmt.Sprintf(
				"browser rendering timed out after %s: %v",
				f.requestTimeout,
				err,
			)
			return FetchedPage{}, pageErrorWithCode(
				rawURL,
				detail,
				http.StatusGatewayTimeout,
				"timeout",
			)
		}
		return FetchedPage{}, pageError(
			rawURL,
			fmt.Sprintf("the browser renderer failed: %v", err),
			http.StatusBadGateway,
		)
	}
	parsed, err := parseURLForCrawl(page.URL, f.testHosts)
	if err != nil || !sameSite(parsed.Hostname(), siteHost) {
		return FetchedPage{}, pageError(rawURL, "the browser renderer returned an unsafe page URL.", http.StatusBadGateway)
	}
	if int64(len(page.Body)) > f.maxBytes {
		return FetchedPage{}, pageError(rawURL, "the response exceeds the configured size limit.", http.StatusRequestEntityTooLarge)
	}
	page.URL = canonicalURL(parsed)
	page.RenderingMode = "external_browser"
	if modeProvider, ok := f.renderer.(interface{ RenderingMode() string }); ok {
		page.RenderingMode = modeProvider.RenderingMode()
	}
	return page, nil
}

func (c *Crawler) crawl(ctx context.Context, request CrawlRequest, renderer Renderer) (CrawlResult, error) {
	testHosts := make(map[string]struct{}, len(c.options.AllowPrivateTestHosts))
	for _, host := range c.options.AllowPrivateTestHosts {
		testHosts[strings.ToLower(strings.TrimSuffix(host, "."))] = struct{}{}
	}
	start, err := parseURLForCrawl(request.WebsiteURL, testHosts)
	if err != nil {
		return CrawlResult{}, badURL()
	}
	maxPages, maxDepth, err := c.boundedOptions(request)
	if err != nil {
		return CrawlResult{}, err
	}
	selectors, err := compileSelectors(request.Selectors)
	if err != nil {
		return CrawlResult{}, NewRequestError(err.Error())
	}

	if request.RenderJS && renderer == nil {
		return CrawlResult{}, statusError(
			http.StatusNotImplemented,
			"JavaScript rendering is not available in this service.",
		)
	}
	siteHost := start.Hostname()
	state := crawlState{}
	if err := c.waitDomain(ctx, &state, c.options.DomainDelay); err != nil {
		return CrawlResult{}, err
	}
	rootFetched, err := c.fetchStaticOrBrowser(
		ctx,
		canonicalURL(start),
		siteHost,
		renderer,
		request.RenderJS,
		testHosts,
	)
	state.lastFetch = time.Now()
	if err != nil {
		return CrawlResult{}, err
	}
	rootFinalURL, err := parseURLForCrawl(rootFetched.URL, testHosts)
	if err != nil || !sameSite(rootFinalURL.Hostname(), siteHost) {
		return CrawlResult{}, pageError(request.WebsiteURL, "the page redirected to an unsafe destination.", http.StatusBadGateway)
	}
	rootFetched.URL = canonicalURL(rootFinalURL)
	if rootFetched.StatusCode >= 400 {
		return CrawlResult{}, remoteStatusError(
			rootFetched.URL,
			rootFetched.StatusCode,
		)
	}
	if !isHTML(rootFetched) {
		return CrawlResult{}, pageError(rootFetched.URL, "the homepage returned a non-HTML response.", http.StatusBadGateway)
	}
	siteType := c.websiteTypeClassifier.Classify(rootFetched.URL, rootFetched.Body)
	strategy := strategyForSiteType(siteType)
	strategySelectors, err := compileStrategySelectors(selectors, strategy)
	if err != nil {
		return CrawlResult{}, statusError(http.StatusInternalServerError, "The selected crawl strategy is invalid.")
	}
	root, err := parseHTML(rootFetched, strategySelectors)
	if err != nil {
		return CrawlResult{}, pageError(rootFetched.URL, "the HTML response could not be parsed.", http.StatusBadGateway)
	}
	root.page.RenderingMode = rootFetched.RenderingMode
	if !request.RenderJS && shouldFallbackToBrowser(root) {
		if renderer == nil {
			return CrawlResult{}, statusError(
				http.StatusNotImplemented,
				"JavaScript rendering is required for this page, but the browser renderer is unavailable.",
			)
		}
		rootFetched, err = (rendererFetcher{
			renderer:       renderer,
			requestTimeout: c.options.RequestTimeout,
			maxBytes:       c.options.MaxResponseBytes,
			testHosts:      testHosts,
		}).Fetch(ctx, rootFetched.URL, siteHost)
		if err != nil {
			return CrawlResult{}, err
		}
		if rootFetched.StatusCode >= 400 {
			return CrawlResult{}, remoteStatusError(
				rootFetched.URL,
				rootFetched.StatusCode,
			)
		}
		if !isHTML(rootFetched) {
			return CrawlResult{}, pageError(rootFetched.URL, "the homepage returned a non-HTML response.", http.StatusBadGateway)
		}
		siteType = c.websiteTypeClassifier.Classify(rootFetched.URL, rootFetched.Body)
		strategy = strategyForSiteType(siteType)
		strategySelectors, err = compileStrategySelectors(selectors, strategy)
		if err != nil {
			return CrawlResult{}, statusError(http.StatusInternalServerError, "The selected crawl strategy is invalid.")
		}
		root, err = parseHTML(rootFetched, strategySelectors)
		if err != nil {
			return CrawlResult{}, pageError(rootFetched.URL, "the rendered HTML response could not be parsed.", http.StatusBadGateway)
		}
		root.page.RenderingMode = rootFetched.RenderingMode
		state.lastFetch = time.Now()
	}
	siteType = strategy.SiteType()
	websiteTopics := c.websiteTopicClassifier.Classify(rootFetched.URL, rootFetched.Body)
	rootFetched.Body = nil

	pages := []parsedPage{root}
	rootFinalKey := crawlURLKey(rootFetched.URL)
	visited := map[string]struct{}{
		crawlURLKey(canonicalURL(start)): {},
		rootFinalKey:                     {},
	}
	seen := map[string]struct{}{
		crawlURLKey(canonicalURL(start)): {},
		rootFinalKey:                     {},
	}
	candidates := categoryCandidates(root.page.Links, siteHost)
	queue, queueTruncated := enqueueLinks(nil, root.page.Links, 0, maxDepth, c.options.MaxQueue, seen, siteHost, strategy)
	attemptedPages := 1

	for attemptedPages < maxPages && len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return CrawlResult{}, err
		}
		entry := queue[0]
		queue = queue[1:]
		if _, exists := visited[crawlURLKey(entry.url)]; exists {
			continue
		}
		if err := c.waitDomain(ctx, &state, c.options.DomainDelay); err != nil {
			return CrawlResult{}, err
		}
		attemptedPages++
		requestKey := crawlURLKey(entry.url)
		fetched, page, fetchErr := c.fetchAndParsePage(
			ctx,
			entry.url,
			siteHost,
			strategySelectors,
			renderer,
			request.RenderJS,
			testHosts,
		)
		state.lastFetch = time.Now()
		if fetchErr != nil {
			if errors.Is(fetchErr, context.Canceled) || errors.Is(fetchErr, context.DeadlineExceeded) {
				return CrawlResult{}, fetchErr
			}
			visited[requestKey] = struct{}{}
			pages = append(pages, parsedPage{page: Page{
				URL:      entry.url,
				Error:    fetchErr.Error(),
				Headings: []string{},
				Links:    []Link{},
			}})
			continue
		}
		finalURL, parseErr := parseURLForCrawl(fetched.URL, testHosts)
		if parseErr != nil || !sameSite(finalURL.Hostname(), siteHost) {
			continue
		}
		finalURLString := canonicalURL(finalURL)
		finalKey := crawlURLKey(finalURLString)
		if _, exists := visited[finalKey]; exists && finalKey != requestKey {
			visited[requestKey] = struct{}{}
			continue
		}
		visited[requestKey] = struct{}{}
		visited[finalKey] = struct{}{}
		for category, candidate := range candidates {
			if sameURL(candidate, entry.url) {
				candidates[category] = finalURLString
			}
		}
		if fetched.StatusCode >= 400 || !isHTML(fetched) {
			fetched.Body = nil
			detail := ""
			if fetched.StatusCode >= 400 {
				detail = httpStatusDetail(fetched.StatusCode)
			} else {
				detail = "The response was not HTML and was not parsed."
			}
			pages = append(pages, parsedPage{page: Page{
				URL:           finalURLString,
				StatusCode:    fetched.StatusCode,
				RenderingMode: fetched.RenderingMode,
				Error:         detail,
				Headings:      []string{},
				Links:         []Link{},
			}})
			continue
		}
		fetched.Body = nil
		page.page.URL = finalURLString
		pages = append(pages, page)
		if entry.depth < maxDepth {
			var truncated bool
			queue, truncated = enqueueLinks(queue, page.page.Links, entry.depth, maxDepth, c.options.MaxQueue, seen, siteHost, strategy)
			queueTruncated = queueTruncated || truncated
		}
	}

	truncated := queueTruncated || (len(queue) > 0 && attemptedPages >= maxPages)
	return buildResult(canonicalURL(start), siteType, websiteTopics, pages, candidates, "", maxPages, maxDepth, truncated), nil
}

func (c *Crawler) fetchStaticOrBrowser(
	ctx context.Context,
	rawURL string,
	siteHost string,
	renderer Renderer,
	forceBrowser bool,
	testHosts map[string]struct{},
) (FetchedPage, error) {
	if forceBrowser {
		return (rendererFetcher{
			renderer:       renderer,
			requestTimeout: c.options.RequestTimeout,
			maxBytes:       c.options.MaxResponseBytes,
			testHosts:      testHosts,
		}).Fetch(ctx, rawURL, siteHost)
	}
	page, err := c.fetcher.Fetch(ctx, rawURL, siteHost)
	if err == nil {
		page.RenderingMode = "http_only"
	}
	return page, err
}

func (c *Crawler) fetchAndParsePage(
	ctx context.Context,
	rawURL string,
	siteHost string,
	selectors map[string]cascadia.Selector,
	renderer Renderer,
	forceBrowser bool,
	testHosts map[string]struct{},
) (FetchedPage, parsedPage, error) {
	fetched, err := c.fetchStaticOrBrowser(
		ctx,
		rawURL,
		siteHost,
		renderer,
		forceBrowser,
		testHosts,
	)
	if err != nil || fetched.StatusCode >= 400 || !isHTML(fetched) {
		return fetched, parsedPage{}, err
	}
	parsed, err := parseHTML(fetched, selectors)
	if err != nil {
		return fetched, parsedPage{}, err
	}
	parsed.page.RenderingMode = fetched.RenderingMode
	if forceBrowser || !shouldFallbackToBrowser(parsed) {
		return fetched, parsed, nil
	}
	if renderer == nil {
		return FetchedPage{}, parsedPage{}, statusError(
			http.StatusNotImplemented,
			"JavaScript rendering is required for a discovered page, but the browser renderer is unavailable.",
		)
	}
	fetched, err = (rendererFetcher{
		renderer:       renderer,
		requestTimeout: c.options.RequestTimeout,
		maxBytes:       c.options.MaxResponseBytes,
		testHosts:      testHosts,
	}).Fetch(ctx, fetched.URL, siteHost)
	if err != nil || fetched.StatusCode >= 400 || !isHTML(fetched) {
		return fetched, parsedPage{}, err
	}
	parsed, err = parseHTML(fetched, selectors)
	if err != nil {
		return fetched, parsedPage{}, err
	}
	parsed.page.RenderingMode = fetched.RenderingMode
	return fetched, parsed, nil
}

func (c *Crawler) waitDomain(ctx context.Context, state *crawlState, delay time.Duration) error {
	if state.lastFetch.IsZero() {
		return nil
	}
	remaining := delay - time.Since(state.lastFetch)
	return waitContext(ctx, remaining)
}

func isHTML(page FetchedPage) bool {
	contentType := strings.ToLower(page.ContentType)
	if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "application/xhtml+xml") {
		return true
	}
	if contentType != "" {
		return false
	}
	prefix := strings.ToLower(strings.TrimSpace(string(page.Body[:min(len(page.Body), 256)])))
	return strings.HasPrefix(prefix, "<!doctype html") ||
		strings.HasPrefix(prefix, "<html") || strings.Contains(prefix, "<body")
}

func categoryScore(link Link) int {
	parsed, _ := url.Parse(link.URL)
	searchable := strings.ToLower(parsed.Path + " " + link.Label)
	best := 0
	for _, terms := range categoryTerms {
		score := 0
		for _, term := range terms {
			if strings.Contains(searchable, term) {
				score++
			}
		}
		if score > best {
			best = score
		}
	}
	return best
}

func categoryCandidates(links []Link, siteHost string) map[string]string {
	candidates := make(map[string]string, len(categoryTerms))
	scores := make(map[string]int, len(categoryTerms))
	for category, terms := range categoryTerms {
		for _, link := range links {
			if !sameSite(hostOf(link.URL), siteHost) {
				continue
			}
			parsed, err := url.Parse(link.URL)
			if err != nil {
				continue
			}
			searchable := strings.ToLower(parsed.Path + " " + link.Label)
			score := 0
			for _, term := range terms {
				if strings.Contains(searchable, term) {
					score++
				}
			}
			if score > scores[category] {
				scores[category] = score
				candidates[category] = link.URL
			}
		}
	}
	return candidates
}

func enqueueLinks(
	queue []crawlEntry,
	links []Link,
	depth, maxDepth, maxQueue int,
	seen map[string]struct{},
	siteHost string,
	strategy CrawlStrategy,
) ([]crawlEntry, bool) {
	if depth >= maxDepth {
		return queue, false
	}
	truncated := false
	ordered := append([]Link(nil), links...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return strategy.LinkPriority(ordered[i]) > strategy.LinkPriority(ordered[j])
	})
	for _, link := range ordered {
		if !sameSite(hostOf(link.URL), siteHost) {
			continue
		}
		if !isLikelyHTMLURL(link.URL) {
			continue
		}
		key := crawlURLKey(link.URL)
		if _, exists := seen[key]; exists {
			continue
		}
		if len(seen) >= maxQueue {
			truncated = true
			break
		}
		seen[key] = struct{}{}
		queue = append(queue, crawlEntry{url: link.URL, depth: depth + 1})
	}
	return queue, truncated
}

func isLikelyHTMLURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".3gp", ".7z", ".aac", ".apk", ".asf", ".asx", ".avi", ".bmp",
		".css", ".csv", ".dmg", ".doc",
		".docx", ".eot", ".exe", ".flac", ".gif", ".gz", ".ico", ".iso",
		".f4v", ".flv", ".jpeg", ".jpg", ".js", ".json", ".m2ts", ".m3u",
		".m3u8", ".map", ".m4a", ".m4v", ".mkv", ".mov",
		".mp3", ".mp4", ".mpeg", ".mpg", ".odp", ".ods", ".odt", ".ogg",
		".ogv", ".otf", ".pdf", ".png", ".ppt", ".pptx", ".ram", ".rar",
		".rm", ".rss", ".svg", ".swf",
		".tar", ".tif", ".tiff", ".ttf", ".wav", ".webm", ".webp", ".woff",
		".vob", ".wma", ".wmv", ".woff2", ".xls", ".xlsx", ".xml", ".zip":
		return false
	default:
		return true
	}
}

func buildResult(websiteURL string, siteType SiteType, websiteTopics []string, pages []parsedPage, candidates map[string]string, renderingMode string, maxPages, maxDepth int, truncated bool) CrawlResult {
	renderingMode = aggregateRenderingMode(pages, renderingMode)
	result := CrawlResult{
		WebsiteURL:    websiteURL,
		SiteType:      siteType,
		WebsiteTopics: websiteTopics,
		Emails:        []string{},
		SocialLinks:   []string{},
		Phones:        []string{},
		CompanyLinks:  [][2]string{},
		Pages:         make([]Page, 0, len(pages)),
		RenderingMode: renderingMode,
		MaxPages:      maxPages,
		MaxDepth:      maxDepth,
		Truncated:     truncated,
	}

	emails := make(map[string]struct{})
	social := make(map[string]struct{})
	phones := make(map[string]struct{})
	companyLinks := make(map[[2]string]struct{})
	categoryContent := make(map[string]parsedPage, len(categoryTerms))
	for _, page := range pages {
		result.Pages = append(result.Pages, page.page)
		for _, email := range page.emails {
			emails[email] = struct{}{}
		}
		for _, link := range page.socialURLs {
			social[link] = struct{}{}
		}
		for _, phone := range page.phones {
			phones[phone] = struct{}{}
		}
		for _, link := range page.company {
			companyLinks[link] = struct{}{}
		}
		for category, candidate := range candidates {
			if sameURL(candidate, page.page.URL) && page.page.StatusCode < 400 {
				categoryContent[category] = page
			}
		}
	}
	if len(pages) > 0 && pages[0].page.StatusCode < 400 {
		homeURL := pages[0].page.URL
		homeContent := pages[0].page.Text
		result.HomePageURL = &homeURL
		result.HomeContent = &homeContent
		result.Language = pages[0].page.Language
	}
	result.Emails = sortedKeys(emails)
	result.SocialLinks = sortedKeys(social)
	result.Phones = sortedKeys(phones)
	for link := range companyLinks {
		result.CompanyLinks = append(result.CompanyLinks, link)
	}
	sort.Slice(result.CompanyLinks, func(i, j int) bool {
		if result.CompanyLinks[i][0] == result.CompanyLinks[j][0] {
			return result.CompanyLinks[i][1] < result.CompanyLinks[j][1]
		}
		return result.CompanyLinks[i][0] < result.CompanyLinks[j][0]
	})

	assign := func(category string, pageURL **string, content **string) {
		page, ok := categoryContent[category]
		if !ok {
			return
		}
		urlValue := page.page.URL
		contentValue := page.page.Text
		*pageURL = &urlValue
		*content = &contentValue
	}
	assign("about", &result.AboutPageURL, &result.AboutContent)
	assign("blog", &result.BlogPageURL, &result.BlogContent)
	assign("service", &result.ServicePageURL, &result.ServiceContent)
	assign("contact", &result.ContactPageURL, &result.ContactContent)
	assign("goals", &result.GoalsPageURL, &result.GoalsContent)

	if result.GoalsContent == nil && result.AboutContent != nil {
		var goalLines []string
		for _, sentence := range strings.FieldsFunc(*result.AboutContent, func(r rune) bool {
			return r == '.' || r == '!' || r == '?'
		}) {
			lower := strings.ToLower(sentence)
			for _, term := range categoryTerms["goals"] {
				if strings.Contains(lower, term) {
					goalLines = append(goalLines, strings.TrimSpace(sentence))
					break
				}
			}
		}
		if len(goalLines) > 0 {
			pageURL := *result.AboutPageURL
			content := compactText(strings.Join(goalLines, ". "), maxPageTextRunes)
			result.GoalsPageURL = &pageURL
			result.GoalsContent = &content
		}
	}
	return result
}

func aggregateRenderingMode(pages []parsedPage, fallback string) string {
	mode := ""
	for _, page := range pages {
		current := page.page.RenderingMode
		if current == "" {
			continue
		}
		if mode == "" {
			mode = current
			continue
		}
		if mode != current {
			return "mixed"
		}
	}
	if mode != "" {
		return mode
	}
	return fallback
}

func sameURL(left, right string) bool {
	a, errA := url.Parse(left)
	b, errB := url.Parse(right)
	if errA != nil || errB != nil {
		return false
	}
	return canonicalURL(a) == canonicalURL(b)
}

func crawlURLKey(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	host := strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
	if port := parsed.Port(); port != "" {
		parsed.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		parsed.Host = "[" + host + "]"
	} else {
		parsed.Host = host
	}
	return canonicalURL(parsed)
}

func sortedKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for value := range values {
		keys = append(keys, value)
	}
	sort.Strings(keys)
	return keys
}
