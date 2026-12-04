package crawler

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"website-crawler-worker/internal/config"
)

type Renderer interface {
	Render(context.Context, string, string) (FetchedPage, error)
}

type Options struct {
	RequestTimeout        time.Duration
	MaxCrawlDuration      time.Duration
	MaxResponseBytes      int64
	MaxPages              int
	MaxDepth              int
	MaxQueue              int
	MaxRetries            int
	RetryMaxDelay         time.Duration
	DomainDelay           time.Duration
	UserAgent             string
	AllowPrivateTestHosts []string
}

type Manager struct {
	crawler       *Crawler
	renderer      Renderer
	rendererClose func() error
	active        chan struct{}
	waiting       chan struct{}
}

type Crawler struct {
	options                Options
	fetcher                pageFetcher
	websiteTypeClassifier  WebsiteTypeClassifier
	websiteTopicClassifier WebsiteTopicClassifier
}

func NewManager(cfg config.Config) (*Manager, error) {
	options := Options{
		RequestTimeout:   cfg.RequestTimeout,
		MaxCrawlDuration: cfg.MaxCrawlDuration,
		MaxResponseBytes: cfg.MaxResponseBytes,
		MaxPages:         cfg.MaxPages,
		MaxDepth:         cfg.MaxDepth,
		MaxQueue:         cfg.MaxQueue,
		MaxRetries:       cfg.MaxRetries,
		RetryMaxDelay:    cfg.RetryMaxDelay,
		DomainDelay:      cfg.DomainDelay,
		UserAgent:        cfg.UserAgent,
	}
	renderer := &lazyRenderer{
		factory: func() (Renderer, error) {
			return NewChromiumRenderer(options, cfg.ChromeExecutable)
		},
	}
	manager, err := NewManagerWithOptions(options, renderer)
	if err != nil {
		_ = renderer.Close()
		return nil, err
	}
	manager.rendererClose = renderer.Close
	return manager, nil
}

type lazyRenderer struct {
	mu       sync.Mutex
	factory  func() (Renderer, error)
	renderer Renderer
	initErr  error
	closed   bool
}

func (r *lazyRenderer) get() (Renderer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("browser renderer is closed")
	}
	if r.renderer == nil && r.initErr == nil {
		r.renderer, r.initErr = r.factory()
	}
	return r.renderer, r.initErr
}

func (r *lazyRenderer) Render(
	ctx context.Context,
	rawURL string,
	siteHost string,
) (FetchedPage, error) {
	renderer, err := r.get()
	if err != nil {
		return FetchedPage{}, err
	}
	return renderer.Render(ctx, rawURL, siteHost)
}

func (r *lazyRenderer) RenderingMode() string {
	return "embedded_browser"
}

func (r *lazyRenderer) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if closer, ok := r.renderer.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

func NewManagerWithOptions(options Options, renderer Renderer) (*Manager, error) {
	if options.RequestTimeout <= 0 || options.MaxCrawlDuration <= 0 ||
		options.MaxResponseBytes <= 0 ||
		options.MaxPages < 1 || options.MaxQueue < 1 ||
		options.MaxDepth < 0 ||
		options.MaxRetries < 0 || options.RetryMaxDelay < 0 ||
		options.DomainDelay < 0 || options.UserAgent == "" {
		return nil, statusError(http.StatusInternalServerError, "Invalid crawler configuration.")
	}
	fetcher := newHTTPFetcher(options)
	return &Manager{
		crawler: &Crawler{
			options: options,
			fetcher: fetcher,
		},
		renderer: renderer,
		active:   make(chan struct{}, 1),
		waiting:  make(chan struct{}, 1),
	}, nil
}

func (m *Manager) Close() error {
	if m.rendererClose == nil {
		return nil
	}
	return m.rendererClose()
}

func (m *Manager) Crawl(requestContext context.Context, request CrawlRequest) (CrawlResult, error) {
	select {
	case m.active <- struct{}{}:
	default:
		select {
		case m.waiting <- struct{}{}:
			defer func() { <-m.waiting }()
			select {
			case m.active <- struct{}{}:
			case <-requestContext.Done():
				return CrawlResult{}, requestContext.Err()
			}
		default:
			return CrawlResult{}, statusError(http.StatusServiceUnavailable, "The crawler and its bounded wait queue are busy.")
		}
	}
	defer func() { <-m.active }()
	ctx, cancel := context.WithTimeout(requestContext, m.crawler.options.MaxCrawlDuration)
	defer cancel()
	return m.crawler.crawl(ctx, request, m.renderer)
}

func (c *Crawler) boundedOptions(request CrawlRequest) (int, int, error) {
	maxPages := c.options.MaxPages
	maxDepth := c.options.MaxDepth
	if request.MaxPages != nil {
		if *request.MaxPages < 1 || *request.MaxPages > 50 {
			return 0, 0, NewRequestError("max_pages must be between 1 and 50.")
		}
		if *request.MaxPages < maxPages {
			maxPages = *request.MaxPages
		}
	}
	if request.MaxDepth != nil {
		if *request.MaxDepth < 0 || *request.MaxDepth > 10 {
			return 0, 0, NewRequestError("max_depth must be between 0 and 10.")
		}
		if *request.MaxDepth < maxDepth {
			maxDepth = *request.MaxDepth
		}
	}
	return maxPages, maxDepth, nil
}

type crawlState struct {
	lastFetch time.Time
}
