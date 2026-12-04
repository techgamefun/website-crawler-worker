package crawler_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "website-crawler-worker/internal/crawler"
)

func TestClassifySiteTypeFromURL(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		wantType SiteType
	}{
		{"news and editorial host hint", "https://cnn.com/", SiteTypeNewsEditorial},
		{"ecommerce host hint", "https://amazon.com/", SiteTypeEcommerceRetail},
		{"documentation", "https://docs.example.com/api/reference", SiteTypeDocumentation},
		{"software host hint", "https://app.example.com/", SiteTypeSaaSCorporate},
		{"directory host hint", "https://yellowpages.com/", SiteTypeDirectories},
		{"forum host hint", "https://reddit.com/", SiteTypeForums},
		{"jobs host hint", "https://indeed.com/", SiteTypeJobBoards},
		{"events host hint", "https://eventbrite.com/", SiteTypeEventTicketing},
		{"academic research host hint", "https://arxiv.org/", SiteTypeAcademicResearch},
		{"podcast host hint", "https://spotify.com/", SiteTypeAudioPodcast},
		{"crowdfunding host hint", "https://kickstarter.com/", SiteTypeCrowdfunding},
		{"software catalog host hint", "https://softonic.com/", SiteTypeSoftwareCatalogs},
		{"help center subdomain hint", "https://help.example.com/", SiteTypeHelpCenters},
		{"industry path alone is insufficient", "https://example.com/properties", SiteTypeGeneric},
		{"unknown", "https://example.com/", SiteTypeGeneric},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := (WebsiteTypeClassifier{}).Classify(test.url, nil); got != test.wantType {
				t.Fatalf("WebsiteTypeClassifier.Classify(%q) = %q, want %q", test.url, got, test.wantType)
			}
		})
	}
}

func TestClassifySiteTypeFromInitialHTML(t *testing.T) {
	tests := []struct {
		name     string
		html     string
		wantType SiteType
	}{
		{
			name:     "product schema",
			html:     `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product"}</script>`,
			wantType: SiteTypeEcommerceRetail,
		},
		{
			name:     "news article schema",
			html:     `<script type="application/ld+json">{"@context":"https://schema.org","@type":"NewsArticle"}</script>`,
			wantType: SiteTypeNewsEditorial,
		},
		{
			name:     "documentation metadata",
			html:     `<meta name="description" content="Developer documentation and technical reference"><meta name="generator" content="Docusaurus">`,
			wantType: SiteTypeDocumentation,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			html := []byte("<html><head>" + test.html + "</head><body>Content</body></html>")
			if got := (WebsiteTypeClassifier{}).Classify("https://example.com/", html); got != test.wantType {
				t.Fatalf("WebsiteTypeClassifier.Classify = %q, want %q", got, test.wantType)
			}
		})
	}
}

func TestWebsiteTopicClassifierUsesIndependentSubjectRules(t *testing.T) {
	classifier := WebsiteTopicClassifier{}
	tests := []struct {
		name string
		url  string
		html string
		want string
	}{
		{
			name: "property management",
			url:  "https://example.com/",
			html: `<html><head><title>Property Management</title>
				<meta name="description" content="Property management for rental properties"></head><body>
				<h1>Property management services for landlords</h1>
				<p>We manage rental properties, tenants, and homes for rent.</p>
			</body></html>`,
			want: "real estate",
		},
		{
			name: "manufacturing",
			url:  "https://example.com/",
			html: `<html><head><meta name="description" content="Industrial manufacturing company"></head>
				<body><h1>Manufacturing Solutions</h1><p>Custom manufacturing and industrial equipment.</p></body></html>`,
			want: "manufacturing and industry",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := classifier.Classify(test.url, []byte(test.html))
			if len(got) == 0 || got[0] != test.want {
				t.Fatalf("WebsiteTopicClassifier.Classify() = %#v, want top topic %q", got, test.want)
			}
		})
	}
}

func TestWebsiteTopicClassifierDoesNotMatchPartialWords(t *testing.T) {
	got := (WebsiteTopicClassifier{}).Classify("https://through.example/", nil)
	for _, topic := range got {
		if topic == "hr and staffing" {
			t.Fatalf("partial URL token unexpectedly classified as a topic: %#v", got)
		}
	}
}

func TestWebsiteTopicClassifierMatchesCommonPluralForms(t *testing.T) {
	html := []byte(`<html><head>
		<title>Child Development Guide and Short Story Reviews</title>
		<meta name="description" content="Parenting tips and book reviews">
	</head><body>
		<h1>Child Development and Short Story Collection</h1>
		<p>Child development, toddler activities, book reviews, short stories, and reading lists.</p>
	</body></html>`)
	topics := (WebsiteTopicClassifier{}).Classify("https://example.com/", html)
	for _, expected := range []string{"parenting and family", "books and literature"} {
		if !containsSignal(topics, expected) {
			t.Errorf("topics %#v do not include %q", topics, expected)
		}
	}
}

func TestWebsiteTypeAndTopicClassifiersReturnIndependentLabels(t *testing.T) {
	rawURL := "https://example.com/"
	html := []byte(`<html><head><title>Property Management SaaS</title>
		<meta name="description" content="Property management for rental properties and real estate software"></head>
		<body><h1>Real estate software</h1>
		<p>Our platform helps landlords manage tenants and rental properties. Book a demo.</p>
		<a href="/pricing">Pricing</a><a href="/login">Sign In</a></body></html>`)

	siteType := (WebsiteTypeClassifier{}).Classify(rawURL, html)
	topics := (WebsiteTopicClassifier{}).Classify(rawURL, html)
	if siteType != SiteTypeSaaSCorporate {
		t.Fatalf("website type = %q, want %q", siteType, SiteTypeSaaSCorporate)
	}
	if len(topics) == 0 || topics[0] != "real estate" {
		t.Fatalf("website topics = %#v, want real estate first", topics)
	}
}

func TestCrawlReturnsWebsiteTopicsSeparatelyFromWebsiteType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html><head><title>Property Management SaaS</title>
			<meta name="description" content="Property management for rental properties and real estate software"></head>
			<body><h1>Real estate software</h1>
			<p>Our platform helps landlords manage tenants and rental properties. Book a demo.</p>
			<a href="/pricing">Pricing</a><a href="/login">Sign In</a></body></html>`)
	}))
	defer server.Close()

	manager := testManager(t, server, 1, 0, 0)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if result.SiteType != SiteTypeSaaSCorporate {
		t.Fatalf("website type = %q, want %q", result.SiteType, SiteTypeSaaSCorporate)
	}
	if len(result.WebsiteTopics) == 0 || result.WebsiteTopics[0] != "real estate" {
		t.Fatalf("website topics = %#v, want real estate first", result.WebsiteTopics)
	}
}

func TestCrawlUsesDetectedStrategyForPriorityAndExtraction(t *testing.T) {
	requested := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<html><head><title>Developer Documentation</title></head><body>
				<main>API reference and documentation</main>
				<a href="/about">About the company</a>
				<a href="/guides/quickstart">Quickstart guide</a>
			</body></html>`)
		case "/guides/quickstart":
			requested <- r.URL.Path
			fmt.Fprint(w, `<html><body><main>Install and configure the package.</main></body></html>`)
		default:
			requested <- r.URL.Path
			fmt.Fprint(w, `<html><body>About the company.</body></html>`)
		}
	}))
	defer server.Close()

	manager := testManager(t, server, 2, 1, 0)
	result, err := manager.Crawl(context.Background(), CrawlRequest{WebsiteURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if result.SiteType != SiteTypeDocumentation {
		t.Fatalf("got site type %q, want %q", result.SiteType, SiteTypeDocumentation)
	}
	if path := <-requested; path != "/guides/quickstart" {
		t.Fatalf("strategy selected %q first, want documentation guide", path)
	}
	if got := result.Pages[0].Selected["site_documentation_content"]; !strings.Contains(got, "API reference") {
		t.Fatalf("documentation extraction selector was not applied: %q", got)
	}
}
