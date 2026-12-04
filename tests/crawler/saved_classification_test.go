package crawler_test

import . "website-crawler-worker/internal/crawler"

import "testing"

func TestClassifySavedWebsiteUsesPersistedHomepageEvidence(t *testing.T) {
	result := ClassifySavedWebsite(SavedClassificationRequest{
		WebsiteURL: "https://example.com/",
		BodyText:   "Real estate software. Our platform helps landlords manage tenants and rental properties. Book a demo.",
		Signals: ClassificationSignals{
			PageTitle:       "Property Management SaaS",
			MetaDescription: "Property management for rental properties and real estate software",
			HeadingTexts:    []string{"Real estate software"},
			NavLinkTexts:    []string{"Pricing", "Sign In"},
			CTATexts:        []string{"Book a demo"},
		},
	})

	if result.SiteType != SiteTypeSaaSCorporate {
		t.Fatalf("website type = %q, want %q", result.SiteType, SiteTypeSaaSCorporate)
	}
	if len(result.WebsiteTopics) == 0 || result.WebsiteTopics[0] != "real estate" {
		t.Fatalf("website topics = %#v, want real estate first", result.WebsiteTopics)
	}
}
