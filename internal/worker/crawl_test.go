package worker

import (
	"errors"
	"net/http"
	"reflect"
	"testing"

	"website-crawler-worker/internal/crawler"
)

func TestCrawlResponseFromResultPreservesPageFields(t *testing.T) {
	result := crawler.CrawlResult{
		WebsiteURL:    "https://example.com/",
		SiteType:      crawler.SiteTypeCorporate,
		WebsiteTopics: []string{"analytics"},
		Emails:        []string{"hello@example.com"},
		SocialLinks:   []string{"https://social.example/example"},
		Phones:        []string{"+1 555 555 0100"},
		Pages: []crawler.Page{{
			URL:      "https://example.com/",
			Title:    "Example",
			Text:     "Page text",
			Headings: []string{"Welcome"},
			Links:    []crawler.Link{{URL: "https://example.com/about", Label: "About"}},
			ClassificationSignals: &crawler.ClassificationSignals{
				PageTitle: "Example",
			},
		}},
	}

	got, err := crawlResponseFromResult(result)
	if err != nil {
		t.Fatal(err)
	}
	if got.WebsiteURL != result.WebsiteURL || got.SiteType == nil || *got.SiteType != string(result.SiteType) {
		t.Fatalf("website fields were not preserved: %#v", got)
	}
	if !reflect.DeepEqual(got.WebsiteTopics, result.WebsiteTopics) ||
		!reflect.DeepEqual(got.Emails, result.Emails) ||
		!reflect.DeepEqual(got.SocialLinks, result.SocialLinks) ||
		!reflect.DeepEqual(got.Phones, result.Phones) {
		t.Fatalf("crawl metadata changed: %#v", got)
	}
	if len(got.Pages) != 1 || got.Pages[0].URL != result.Pages[0].URL ||
		got.Pages[0].Text != result.Pages[0].Text ||
		got.Pages[0].ClassificationSignals == nil {
		t.Fatalf("page data was not preserved: %#v", got.Pages)
	}
	if len(got.Pages[0].Links) != 1 {
		t.Fatalf("links = %#v", got.Pages[0].Links)
	}
	link, ok := got.Pages[0].Links[0].(map[string]any)
	if !ok || link["url"] != "https://example.com/about" || link["label"] != "About" {
		t.Fatalf("link shape changed: %#v", got.Pages[0].Links[0])
	}
}

func TestMapCrawlFailurePreservesRetryClassification(t *testing.T) {
	retryable := &crawler.CrawlError{
		Status: http.StatusBadGateway,
		Detail: "hostname lookup failed",
		Code:   "dns_resolution",
	}
	mapped := mapCrawlFailure(retryable)
	var retryErr *retryableCrawlError
	if !errors.As(mapped, &retryErr) || retryErr.Error() != retryable.Error() {
		t.Fatalf("retryable crawl failure mapped to %T (%v)", mapped, mapped)
	}

	permanent := &crawler.CrawlError{
		Status: http.StatusUnprocessableEntity,
		Detail: "website_url is invalid",
		Code:   "invalid_request",
	}
	mapped = mapCrawlFailure(permanent)
	if mapped != permanent {
		t.Fatalf("permanent failure was changed: %T (%v)", mapped, mapped)
	}
}
