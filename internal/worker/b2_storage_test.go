package worker

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCrawlPageProjectionOmitsFullPageContent(t *testing.T) {
	pages := []crawlPage{{
		URL:                   "https://example.test/",
		StatusCode:            200,
		RenderingMode:         "http_only",
		Title:                 "Example",
		Text:                  strings.Repeat("large body ", 100),
		Links:                 []any{"https://example.test/about"},
		ClassificationSignals: json.RawMessage(`{"page_title":"Example"}`),
	}}

	projections, err := encodeCrawlPageProjections(pages)
	if err != nil {
		t.Fatal(err)
	}
	var projection map[string]any
	if err := json.Unmarshal(projections[0], &projection); err != nil {
		t.Fatal(err)
	}
	if _, exists := projection["text"]; exists {
		t.Fatal("database projection contains full page text")
	}
	if _, exists := projection["links"]; exists {
		t.Fatal("database projection contains full page links")
	}
	if projection["url"] != pages[0].URL || projection["status_code"] != float64(200) {
		t.Fatalf("unexpected page projection: %#v", projection)
	}
	if projection["classification_signals"] == nil {
		t.Fatal("page classification signals were not retained")
	}
}

func TestCrawlDocumentOmitsRelationalProjections(t *testing.T) {
	siteType := "saas_corporate_marketing"
	language := "en"
	homeContent := "homepage text"
	document, err := json.Marshal(crawlDocumentForStorage(crawlResponse{
		WebsiteURL:    "https://example.test/",
		SiteType:      &siteType,
		WebsiteTopics: []string{"analytics"},
		Language:      &language,
		HomeContent:   &homeContent,
		Emails:        []string{"hello@example.test"},
		Phones:        []string{"+1 555 0100"},
	}))
	if err != nil {
		t.Fatal(err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(document, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{
		"site_type",
		"website_topics",
		"language",
		"emails",
		"phones",
	} {
		if _, exists := fields[field]; exists {
			t.Errorf("B2 crawl document contains relational field %q", field)
		}
	}
	if string(fields["schema_version"]) != "3" {
		t.Fatalf("schema_version = %s, want 3", fields["schema_version"])
	}
	if _, exists := fields["home_content"]; !exists {
		t.Fatal("B2 crawl document omitted crawl content")
	}
}

func TestCompressCrawlPagesProducesGzipJSON(t *testing.T) {
	input := []byte(`[{"url":"https://example.test/","text":"content"}]`)
	compressed, err := compressCrawlPages(input)
	if err != nil {
		t.Fatal(err)
	}

	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(output) != string(input) {
		t.Fatalf("decompressed data = %s, want %s", output, input)
	}
}

func TestB2StorageUploadsCompressedObjectToConfiguredBucket(t *testing.T) {
	payload := []byte(`[{"url":"https://example.test/","text":"content"}]`)
	compressed, err := compressCrawlPages(payload)
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", request.Method)
		}
		if request.URL.Path != "/private-crawl-data/website-crawls/org/crawl/pages.json.gz" {
			t.Errorf("path = %s, want bucket and object key path", request.URL.Path)
		}
		if request.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("content encoding = %q, want gzip", request.Header.Get("Content-Encoding"))
		}
		if !strings.Contains(request.Header.Get("Authorization"), "Credential=test-key/") {
			t.Errorf("request is not signed with configured B2 key ID")
		}
		body, readErr := io.ReadAll(request.Body)
		if readErr != nil {
			t.Errorf("read object body: %v", readErr)
		} else if string(body) != string(compressed) {
			t.Errorf("uploaded body differs from compressed crawl payload")
		}
		response.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	storage, err := newB2PageDataStorage(t.Context(), Config{
		B2S3Endpoint: server.URL,
		B2KeyID:      "test-key",
		B2AppKey:     "test-secret",
		B2Region:     "us-west-004",
		B2BucketName: "private-crawl-data",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Put(t.Context(), "website-crawls/org/crawl/pages.json.gz", compressed); err != nil {
		t.Fatal(err)
	}
}
