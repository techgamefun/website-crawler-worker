package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"website-crawler-worker/internal/crawler"
)

type crawlManager interface {
	Crawl(context.Context, crawler.CrawlRequest) (crawler.CrawlResult, error)
}

type handler struct {
	manager crawlManager
	logger  *slog.Logger
}

func newHandler(manager crawlManager, logger *slog.Logger) *handler {
	return &handler{
		manager: manager,
		logger:  logger,
	}
}

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	if err := writeJSON(w, http.StatusOK, map[string]string{"status": "ok"}); err != nil {
		h.logger.Error("write health response", "error", err)
	}
}

func (h *handler) crawl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	defer r.Body.Close()

	var request crawler.CrawlRequest
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, crawler.NewPayloadTooLargeError())
			return
		}
		writeError(w, crawler.NewRequestError("Invalid crawl request."))
		return
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		writeError(w, crawler.NewRequestError("Request body must contain one JSON object."))
		return
	}
	if strings.TrimSpace(request.WebsiteURL) == "" {
		writeError(w, crawler.NewRequestError("website_url is required."))
		return
	}
	if len(request.Selectors) > 20 {
		writeError(w, crawler.NewRequestError("At most 20 CSS selectors may be provided."))
		return
	}
	for name, selector := range request.Selectors {
		if strings.TrimSpace(name) == "" || len(name) > 64 || len(selector) == 0 || len(selector) > 256 {
			writeError(w, crawler.NewRequestError("Selector names and expressions must be non-empty and bounded."))
			return
		}
	}

	defer logMemory(h.logger, "crawl")
	result, err := h.manager.Crawl(r.Context(), request)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, crawler.NewTimeoutError())
			return
		}
		writeError(w, err)
		return
	}
	if err := writeJSON(w, http.StatusOK, result); err != nil {
		h.logger.Error("write crawl response", "error", err)
	}
}

func writeMethodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	writeError(w, crawler.NewMethodError())
}
