package api

import (
	"log/slog"
	"net/http"

	"website-crawler-worker/internal/crawler"
)

func Routes(manager crawlManager, requestsPerMinute int, logger *slog.Logger) http.Handler {
	h := newHandler(manager, logger)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", h.health)
	mux.HandleFunc("/crawl", h.crawl)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, crawler.NewNotFoundError())
	})
	return recoverPanics(rateLimit(mux, newRateLimiter(requestsPerMinute)), logger)
}
