package crawler

import (
	"fmt"
	"net/http"
)

type CrawlError struct {
	Status int
	Detail string
	Code   string
}

func (e *CrawlError) Error() string       { return e.Detail }
func (e *CrawlError) HTTPStatus() int     { return e.Status }
func (e *CrawlError) FailureCode() string { return e.Code }

func NewRequestError(detail string) error {
	return &CrawlError{Status: http.StatusUnprocessableEntity, Detail: detail}
}

func NewMethodError() error {
	return &CrawlError{Status: http.StatusMethodNotAllowed, Detail: "Method Not Allowed"}
}

func NewNotFoundError() error {
	return &CrawlError{Status: http.StatusNotFound, Detail: "Not Found"}
}

func NewPayloadTooLargeError() error {
	return &CrawlError{Status: http.StatusRequestEntityTooLarge, Detail: "Request body is too large."}
}

func NewTimeoutError() error {
	return &CrawlError{Status: http.StatusGatewayTimeout, Detail: "The crawl exceeded its configured time limit."}
}

func badURL() error {
	return &CrawlError{
		Status: http.StatusBadRequest,
		Detail: "A public HTTP or HTTPS website URL is required.",
	}
}

func pageError(url, detail string, status int) error {
	code := ""
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		code = "blocked"
	}
	return pageErrorWithCode(url, detail, status, code)
}

func pageErrorWithCode(url, detail string, status int, code string) error {
	return &CrawlError{
		Status: status,
		Detail: fmt.Sprintf("Crawler could not fetch %s: %s", safeDisplayURL(url), detail),
		Code:   code,
	}
}

func remoteStatusError(url string, remoteStatus int) error {
	code := ""
	if remoteStatus == http.StatusForbidden ||
		remoteStatus == http.StatusTooManyRequests {
		code = "blocked"
	}
	return pageErrorWithCode(
		url,
		httpStatusDetail(remoteStatus),
		http.StatusBadGateway,
		code,
	)
}

func httpStatusDetail(status int) string {
	if text := http.StatusText(status); text != "" {
		return fmt.Sprintf("The server returned HTTP %d (%s).", status, text)
	}
	return fmt.Sprintf("The server returned HTTP %d.", status)
}

func statusError(status int, detail string) error {
	return &CrawlError{Status: status, Detail: detail}
}

func safeDisplayURL(rawURL string) string {
	parsed, err := parseURL(rawURL)
	if err != nil {
		return "the requested website"
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}
