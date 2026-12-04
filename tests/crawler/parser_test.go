package crawler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "website-crawler-worker/internal/crawler"
)

func TestParseHTMLExtractsPageLanguage(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "html lang attribute",
			html: `<html lang="fr-CA"><head><title>Bonjour</title></head><body>Salut</body></html>`,
			want: "fr-CA",
		},
		{
			name: "content language metadata",
			html: `<html><head><meta http-equiv="content-language" content="es-MX"></head><body>Hola</body></html>`,
			want: "es-MX",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page := crawlPageForTest(t, test.html)
			if page.Language != test.want {
				t.Fatalf("language = %q, want %q", page.Language, test.want)
			}
		})
	}
}

func TestParseHTMLExtractsBoundedClassificationSignals(t *testing.T) {
	page := crawlPageForTest(t, `<html lang="en"><head>
				<title>Product blog pricing</title>
				<meta name="description" content="Shop online for widgets">
				<meta property="og:title" content="Shop Example">
				<meta property="og:description" content="Online store">
				<meta property="og:type" content="website">
				<meta name="generator" content="Shopify">
				<script type="application/ld+json">
					{"@graph":[{"@type":"Product"},{"@type":["WebSite","Organization"]}]}
				</script>
			</head><body>
				<header><a href="/login">Log in</a></header>
				<nav><a href="/pricing">Pricing</a></nav>
				<main><p>Build better products with our platform.</p></main>
				<article><h1>Post one</h1></article><article>Post two</article>
				<footer><a href="/terms">Terms of Service</a></footer>
				<div itemtype="https://schema.org/Product">
					<span itemprop="price" class="price">$10</span>
				</div>
				<input type="PASSWORD" value="sensitive-value">
				<input name="quantity" value="2">
				<a href="/cart">Cart</a>
				<form action="/checkout"><button>Add to Cart</button></form>
			</body></html>`, "/blog/docs/pricing/checkout?next=/cart")

	signals := page.ClassificationSignals
	if signals == nil {
		t.Fatal("classification signals were not extracted")
	}
	if signals.OGType != "website" || signals.Generator != "Shopify" {
		t.Fatalf("metadata signals = %#v", signals)
	}
	if !containsSignal(signals.MetaClassificationTerms, "shop online") ||
		!containsSignal(signals.MetaClassificationTerms, "online store") {
		t.Fatalf("metadata classifier terms = %#v", signals.MetaClassificationTerms)
	}
	if signals.PageTitle != "Product blog pricing" ||
		!containsSignal(signals.HeadingTexts, "Post one") {
		t.Fatalf("page text signals = %#v", signals)
	}
	if signals.ArticleCount != 2 || signals.PasswordInputCount != 1 {
		t.Fatalf("DOM counts = %#v", signals)
	}
	if !containsSignal(signals.JSONLDSchemaTypes, "product") ||
		!containsSignal(signals.JSONLDSchemaTypes, "website") ||
		!containsSignal(signals.MicrodataSchemaTypes, "product") {
		t.Fatalf("schema types = %#v", signals)
	}
	if len(signals.JSONLDScripts) != 1 ||
		!strings.Contains(signals.JSONLDScripts[0], `"@type":"Product"`) {
		t.Fatalf("JSON-LD contents = %#v", signals.JSONLDScripts)
	}
	if !containsSignal(signals.NavLinkTexts, "Pricing") ||
		!containsSignal(signals.FooterLinkTexts, "Terms of Service") ||
		!containsSignal(signals.HeaderLinkTexts, "Log in") ||
		!containsSignal(signals.CTATexts, "Add to Cart") {
		t.Fatalf("navigation and CTA signals = %#v", signals)
	}
	if signals.FirstParagraphText != "Build better products with our platform." {
		t.Fatalf("first paragraph = %q", signals.FirstParagraphText)
	}
	for _, key := range []string{
		"product_schema", "price_elements", "quantity_inputs",
		"cart_links_or_forms", "checkout_links_or_forms", "add_to_cart_controls",
	} {
		if signals.ShoppingElements[key] == 0 {
			t.Errorf("shopping signal %q missing from %#v", key, signals.ShoppingElements)
		}
	}
	for _, pattern := range []string{"/blog", "/docs", "/pricing", "/checkout"} {
		if !containsSignal(signals.URLPathPatterns, pattern) {
			t.Errorf("path pattern %q missing from %#v", pattern, signals.URLPathPatterns)
		}
	}
	for _, term := range []string{"blog", "checkout"} {
		if !containsSignal(signals.URLClassificationTerms, term) {
			t.Errorf("classifier URL term %q missing from %#v", term, signals.URLClassificationTerms)
		}
	}
	if !containsSignal(signals.BodyClassificationTerms, "add to cart") {
		t.Fatalf("body classifier terms = %#v", signals.BodyClassificationTerms)
	}
	if containsSignal(signals.URLPathPatterns, "/cart") {
		t.Fatalf("query-string path was incorrectly classified: %#v", signals.URLPathPatterns)
	}

	encoded, err := json.Marshal(signals)
	if err != nil {
		t.Fatalf("marshal classification signals: %v", err)
	}
	if strings.Contains(string(encoded), "sensitive-value") {
		t.Fatal("password input value was included in classification signals")
	}
}

func crawlPageForTest(t *testing.T, html string, paths ...string) Page {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 0)
	pageURL := server.URL
	if len(paths) > 0 {
		pageURL += paths[0]
	}
	result, err := manager.Crawl(t.Context(), CrawlRequest{WebsiteURL: pageURL})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Pages) != 1 {
		t.Fatalf("got %d pages, want one", len(result.Pages))
	}
	return result.Pages[0]
}

func containsSignal(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
