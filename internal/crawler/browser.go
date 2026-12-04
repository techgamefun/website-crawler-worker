package crawler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const (
	browserIdlePeriod  = time.Second
	browserIdleMaxWait = 4 * time.Second
)

type browserNetworkTracker struct {
	mu       sync.Mutex
	pending  map[network.RequestID]struct{}
	activity chan struct{}
}

func newBrowserNetworkTracker() *browserNetworkTracker {
	return &browserNetworkTracker{
		pending:  make(map[network.RequestID]struct{}),
		activity: make(chan struct{}, 1),
	}
}

func (t *browserNetworkTracker) start(requestID network.RequestID) {
	t.mu.Lock()
	t.pending[requestID] = struct{}{}
	t.mu.Unlock()
	t.signalActivity()
}

func (t *browserNetworkTracker) finish(requestID network.RequestID) {
	t.mu.Lock()
	delete(t.pending, requestID)
	t.mu.Unlock()
	t.signalActivity()
}

func (t *browserNetworkTracker) hasPending() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.pending) > 0
}

func (t *browserNetworkTracker) signalActivity() {
	select {
	case t.activity <- struct{}{}:
	default:
	}
}

func (t *browserNetworkTracker) waitForIdle(ctx context.Context, idlePeriod, maxWait time.Duration) error {
	maxWaitTimer := time.NewTimer(maxWait)
	defer maxWaitTimer.Stop()
	idleTimer := time.NewTimer(idlePeriod)
	idleChannel := idleTimer.C
	if t.hasPending() {
		stopTimer(idleTimer)
		idleChannel = nil
	}
	defer idleTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-maxWaitTimer.C:
			return nil
		case <-t.activity:
			stopTimer(idleTimer)
			if t.hasPending() {
				idleChannel = nil
				continue
			}
			idleTimer.Reset(idlePeriod)
			idleChannel = idleTimer.C
		case <-idleChannel:
			return nil
		}
	}
}

func stopTimer(timer *time.Timer) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
}

type ChromiumRenderer struct {
	options         Options
	testHosts       map[string]struct{}
	browserContext  context.Context
	cancelBrowser   context.CancelFunc
	cancelAllocator context.CancelFunc
	proxy           *browserProxy
	closeOnce       sync.Once
	closeErr        error
}

func NewChromiumRenderer(options Options, executablePath string) (*ChromiumRenderer, error) {
	testHosts := make(map[string]struct{}, len(options.AllowPrivateTestHosts))
	for _, host := range options.AllowPrivateTestHosts {
		testHosts[strings.ToLower(strings.TrimSuffix(host, "."))] = struct{}{}
	}
	proxy, err := newBrowserProxy(options)
	if err != nil {
		return nil, err
	}
	execOptions := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	if executablePath != "" {
		execOptions = append(execOptions, chromedp.ExecPath(executablePath))
	}
	execOptions = append(execOptions,
		chromedp.Flag("proxy-server", proxy.URL()),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("no-sandbox", false),
	)
	allocatorContext, cancelAllocator := chromedp.NewExecAllocator(context.Background(), execOptions...)
	browserContext, cancelBrowser := chromedp.NewContext(allocatorContext)
	if err := chromedp.Run(browserContext); err != nil {
		cancelBrowser()
		cancelAllocator()
		_ = proxy.Close()
		return nil, fmt.Errorf("start embedded Chromium: %w", err)
	}
	return &ChromiumRenderer{
		options:         options,
		testHosts:       testHosts,
		browserContext:  browserContext,
		cancelBrowser:   cancelBrowser,
		cancelAllocator: cancelAllocator,
		proxy:           proxy,
	}, nil
}

func (r *ChromiumRenderer) RenderingMode() string {
	return "embedded_browser"
}

func (r *ChromiumRenderer) Render(
	parent context.Context,
	rawURL string,
	siteHost string,
) (FetchedPage, error) {
	parsed, err := parseURLForCrawl(rawURL, r.testHosts)
	if err != nil || !sameSite(parsed.Hostname(), siteHost) {
		return FetchedPage{}, badURL()
	}
	ctx, cancelTimeout := context.WithTimeout(parent, r.options.RequestTimeout)
	defer cancelTimeout()
	tabContext, cancelTab := chromedp.NewContext(r.browserContext)
	defer cancelTab()
	runContext, cancelRun := context.WithCancel(tabContext)
	stopCancel := context.AfterFunc(ctx, cancelRun)
	defer func() {
		stopCancel()
		cancelRun()
	}()

	r.proxy.resetBudget()
	tracker := newBrowserNetworkTracker()
	documentResponse := make(chan struct{}, 1)
	requestErrors := make(chan error, 1)
	var targetContextMu sync.RWMutex
	var targetContext context.Context
	var responseMu sync.Mutex
	statusCode := http.StatusOK
	chromedp.ListenTarget(runContext, func(event any) {
		switch event := event.(type) {
		case *network.EventRequestWillBeSent:
			if event.Type != network.ResourceTypeWebSocket &&
				event.Type != network.ResourceTypeEventSource {
				tracker.start(event.RequestID)
			}
		case *network.EventLoadingFinished:
			tracker.finish(event.RequestID)
		case *network.EventLoadingFailed:
			tracker.finish(event.RequestID)
		case *network.EventResponseReceived:
			if event.Type == network.ResourceTypeDocument {
				responseMu.Lock()
				statusCode = int(event.Response.Status)
				responseMu.Unlock()
				select {
				case documentResponse <- struct{}{}:
				default:
				}
			}
		case *fetch.EventRequestPaused:
			go func() {
				targetContextMu.RLock()
				requestContext := targetContext
				targetContextMu.RUnlock()
				if requestContext == nil {
					select {
					case requestErrors <- errors.New("browser request context is unavailable"):
					default:
					}
					return
				}
				if err := r.continueRequest(requestContext, event, siteHost); err != nil &&
					!errors.Is(err, context.Canceled) {
					select {
					case requestErrors <- fmt.Errorf("continue browser request: %w", err):
					default:
					}
				}
			}()
		}
	})

	html := ""
	finalURL := ""
	err = chromedp.Run(runContext,
		chromedp.ActionFunc(func(ctx context.Context) error {
			targetContextMu.Lock()
			targetContext = ctx
			targetContextMu.Unlock()
			return nil
		}),
		network.Enable(),
		fetch.Enable().WithPatterns([]*fetch.RequestPattern{{
			URLPattern:   "*",
			RequestStage: fetch.RequestStageRequest,
		}}),
		emulation.SetUserAgentOverride(r.options.UserAgent),
	)
	if err != nil {
		return FetchedPage{}, r.renderError(parent, ctx, "configure browser", err)
	}
	navigationErr := make(chan error, 1)
	err = chromedp.Run(runContext, chromedp.ActionFunc(func(ctx context.Context) error {
		go func() {
			_, _, errorText, _, err := page.Navigate(parsed.String()).Do(ctx)
			if err != nil {
				navigationErr <- err
				return
			}
			if errorText != "" {
				navigationErr <- fmt.Errorf("page navigation failed: %s", errorText)
			}
		}()
		return nil
	}))
	if err != nil {
		return FetchedPage{}, r.renderError(parent, ctx, "navigate page", err)
	}
	select {
	case <-documentResponse:
	case err := <-requestErrors:
		return FetchedPage{}, r.renderError(parent, ctx, "navigate page", err)
	case err := <-navigationErr:
		return FetchedPage{}, r.renderError(parent, ctx, "navigate page", err)
	case <-ctx.Done():
		return FetchedPage{}, r.renderError(parent, ctx, "navigate page", ctx.Err())
	}
	if err := chromedp.Run(runContext, chromedp.WaitReady("body", chromedp.ByQuery)); err != nil {
		return FetchedPage{}, r.renderError(parent, ctx, "wait for page body", err)
	}
	if err := tracker.waitForIdle(ctx, browserIdlePeriod, browserIdleMaxWait); err != nil {
		return FetchedPage{}, r.renderError(parent, ctx, "wait for browser network idle", err)
	}
	err = chromedp.Run(runContext,
		chromedp.OuterHTML("html", &html, chromedp.ByQuery),
		chromedp.Location(&finalURL),
	)
	if err != nil {
		return FetchedPage{}, r.renderError(parent, ctx, "capture rendered page", err)
	}
	if int64(len(html)) > r.options.MaxResponseBytes {
		return FetchedPage{}, pageError(rawURL, "the rendered document exceeds the configured size limit.", http.StatusRequestEntityTooLarge)
	}
	final, err := parseURLForCrawl(finalURL, r.testHosts)
	if err != nil || !sameSite(final.Hostname(), siteHost) {
		return FetchedPage{}, pageError(rawURL, "the rendered page URL is not allowed.", http.StatusBadGateway)
	}
	responseMu.Lock()
	status := statusCode
	responseMu.Unlock()
	return FetchedPage{
		URL:         canonicalURL(final),
		StatusCode:  status,
		ContentType: "text/html",
		Body:        []byte(html),
	}, nil
}

func (r *ChromiumRenderer) renderError(
	parent context.Context,
	renderContext context.Context,
	stage string,
	cause error,
) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if errors.Is(renderContext.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", stage, context.DeadlineExceeded)
	}
	return fmt.Errorf("%s: %w", stage, cause)
}

func (r *ChromiumRenderer) continueRequest(
	ctx context.Context,
	event *fetch.EventRequestPaused,
	siteHost string,
) error {
	requestURL, err := url.Parse(event.Request.URL)
	allowed := err == nil && (requestURL.Scheme == "http" || requestURL.Scheme == "https")
	if allowed && event.ResourceType == network.ResourceTypeDocument {
		allowed = sameSite(requestURL.Hostname(), siteHost)
	}
	if !allowed {
		return fetch.FailRequest(event.RequestID, network.ErrorReasonBlockedByClient).Do(ctx)
	}
	return fetch.ContinueRequest(event.RequestID).Do(ctx)
}

func (r *ChromiumRenderer) Close() error {
	r.closeOnce.Do(func() {
		r.cancelBrowser()
		r.cancelAllocator()
		r.closeErr = r.proxy.Close()
	})
	return r.closeErr
}

var _ Renderer = (*ChromiumRenderer)(nil)
