package api

import (
	"log/slog"
	"net/http"
	"runtime"
	"sync"
	"time"
)

type rateLimiter struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	rate     float64
	last     time.Time
}

func newRateLimiter(requestsPerMinute int) *rateLimiter {
	capacity := 3.0
	return &rateLimiter{
		tokens:   capacity,
		capacity: capacity,
		rate:     float64(requestsPerMinute) / 60,
		last:     time.Now(),
	}
}

func (l *rateLimiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.tokens += now.Sub(l.last).Seconds() * l.rate
	if l.tokens > l.capacity {
		l.tokens = l.capacity
	}
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func rateLimit(next http.Handler, limiter *rateLimiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/crawl" && !limiter.allow(time.Now()) {
			writeError(w, crawlerRateLimitError{})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type crawlerRateLimitError struct{}

func (crawlerRateLimitError) Error() string   { return "Too many crawl requests." }
func (crawlerRateLimitError) HTTPStatus() int { return http.StatusTooManyRequests }

func recoverPanics(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("HTTP handler panic", "panic", recovered)
				writeError(w, crawlerInternalError{})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type crawlerInternalError struct{}

func (crawlerInternalError) Error() string   { return "The crawler encountered an internal error." }
func (crawlerInternalError) HTTPStatus() int { return http.StatusInternalServerError }

func logMemory(logger *slog.Logger, operation string) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	logger.Info(
		"crawler memory",
		"operation", operation,
		"heap_alloc_bytes", stats.HeapAlloc,
		"heap_inuse_bytes", stats.HeapInuse,
		"heap_sys_bytes", stats.HeapSys,
		"num_gc", stats.NumGC,
	)
}
