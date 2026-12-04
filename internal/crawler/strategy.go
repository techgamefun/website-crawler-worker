package crawler

import (
	"net/url"

	"github.com/andybalholm/cascadia"
)

type CrawlStrategy interface {
	SiteType() SiteType
	LinkPriority(Link) int
	ExtractionSelectors() map[string]string
}

type siteStrategy struct {
	siteType  SiteType
	linkTerms []string
	selectors map[string]string
}

func (s siteStrategy) SiteType() SiteType {
	return s.siteType
}

func (s siteStrategy) LinkPriority(link Link) int {
	if s.siteType == SiteTypeGeneric {
		return categoryScore(link)
	}
	parsed, _ := url.Parse(link.URL)
	searchable := normalizeClassifierText(parsedPath(parsed) + " " + link.Label)
	return scoreTerms(searchable, s.linkTerms, 10) + categoryScore(link)
}

func (s siteStrategy) ExtractionSelectors() map[string]string {
	selectors := make(map[string]string, len(s.selectors))
	for key, selector := range s.selectors {
		selectors[key] = selector
	}
	return selectors
}

func parsedPath(parsed *url.URL) string {
	if parsed == nil {
		return ""
	}
	return parsed.Path
}

var crawlStrategies = map[SiteType]siteStrategy{
	SiteTypeNewsEditorial: {
		siteType:  SiteTypeNewsEditorial,
		linkTerms: []string{"news", "article", "story", "latest", "editorial", "press"},
		selectors: map[string]string{
			"site_article_content": "article, [itemprop='articleBody'], .article-body, .post-content",
			"site_publish_date":    "time[datetime], [itemprop='datePublished']",
		},
	},
	SiteTypeEcommerceRetail: {
		siteType:  SiteTypeEcommerceRetail,
		linkTerms: []string{"product", "products", "shop", "category", "collection", "sale"},
		selectors: map[string]string{
			"site_product_details": "[itemtype*='Product'], [data-product], .product-detail, main",
			"site_product_price":   "[itemprop='price'], [data-price], .price",
		},
	},
	SiteTypeDocumentation: {
		siteType:  SiteTypeDocumentation,
		linkTerms: []string{"docs", "documentation", "guide", "guides", "tutorial", "api", "reference"},
		selectors: map[string]string{
			"site_documentation_content": "main, [role='main'], article, .markdown-body, .prose",
		},
	},
	SiteTypeSaaSCorporate: {
		siteType:  SiteTypeSaaSCorporate,
		linkTerms: []string{"product", "platform", "solutions", "services", "customers", "pricing", "company"},
		selectors: map[string]string{
			"site_marketing_content": "main, [role='main'], .hero, .solution",
		},
	},
	SiteTypeDirectories: {
		siteType:  SiteTypeDirectories,
		linkTerms: []string{"directory", "listing", "listings", "category", "categories", "provider", "business"},
		selectors: map[string]string{
			"site_listing_content": "[itemtype*='ItemList'], [itemtype*='LocalBusiness'], .listing, .directory",
		},
	},
	SiteTypeForums: {
		siteType:  SiteTypeForums,
		linkTerms: []string{"forum", "discussion", "thread", "topic", "community", "question"},
		selectors: map[string]string{
			"site_discussion_content": "[itemtype*='DiscussionForumPosting'], article, .post, .topic",
		},
	},
	SiteTypeGovernment: {
		siteType:  SiteTypeGovernment,
		linkTerms: []string{"services", "benefits", "departments", "programs", "forms", "publications"},
		selectors: map[string]string{
			"site_public_service_content": "main, [role='main'], .service, .government-service",
		},
	},
	SiteTypeJobBoards: {
		siteType:  SiteTypeJobBoards,
		linkTerms: []string{"jobs", "job", "careers", "career", "vacancies", "employers", "salary"},
		selectors: map[string]string{
			"site_job_details": "[itemtype*='JobPosting'], .job-description, .job-detail, main",
		},
	},
	SiteTypeRealEstate: {
		siteType:  SiteTypeRealEstate,
		linkTerms: []string{"property", "properties", "homes", "rent", "sale", "listing", "neighborhood"},
		selectors: map[string]string{
			"site_property_details": "[itemtype*='RealEstateListing'], [itemtype*='Residence'], .property-detail, main",
			"site_property_price":   "[itemprop='price'], .property-price, .listing-price",
		},
	},
	SiteTypeTravelBooking: {
		siteType:  SiteTypeTravelBooking,
		linkTerms: []string{"destinations", "hotels", "flights", "stays", "booking", "rooms", "tours"},
		selectors: map[string]string{
			"site_travel_details": "[itemtype*='Hotel'], [itemtype*='TouristAttraction'], .hotel-detail, main",
		},
	},
	SiteTypeEventTicketing: {
		siteType:  SiteTypeEventTicketing,
		linkTerms: []string{"events", "event", "tickets", "concerts", "festival", "venue", "schedule"},
		selectors: map[string]string{
			"site_event_details": "[itemtype*='Event'], .event-detail, .event-description, main",
		},
	},
	SiteTypeAcademicResearch: {
		siteType:  SiteTypeAcademicResearch,
		linkTerms: []string{"research", "papers", "preprints", "publications", "journals", "authors", "citations"},
		selectors: map[string]string{
			"site_research_content": "[itemtype*='ScholarlyArticle'], .abstract, .paper-content, main",
		},
	},
	SiteTypeLegalRegulatory: {
		siteType:  SiteTypeLegalRegulatory,
		linkTerms: []string{"laws", "regulations", "legislation", "statutes", "cases", "compliance", "rulings"},
		selectors: map[string]string{
			"site_legal_content": "[itemtype*='Legislation'], [itemtype*='LegalCase'], .legal-text, .regulation",
		},
	},
	SiteTypeHealthcare: {
		siteType:  SiteTypeHealthcare,
		linkTerms: []string{"health", "medical", "conditions", "treatments", "doctors", "patients", "services"},
		selectors: map[string]string{
			"site_medical_content": "[itemtype*='MedicalWebPage'], .medical-content, .patient-information, main",
		},
	},
	SiteTypeFoodMenus: {
		siteType:  SiteTypeFoodMenus,
		linkTerms: []string{"menu", "menus", "food", "dishes", "order", "restaurant", "locations"},
		selectors: map[string]string{
			"site_menu_content": "[itemtype*='Menu'], [itemtype*='Recipe'], .menu, .menu-content",
		},
	},
	SiteTypeAutomotive: {
		siteType:  SiteTypeAutomotive,
		linkTerms: []string{"vehicles", "cars", "automotive", "inventory", "dealers", "models", "used"},
		selectors: map[string]string{
			"site_vehicle_details": "[itemtype*='Vehicle'], .vehicle-detail, .vehicle-specifications, main",
			"site_vehicle_price":   "[itemprop='price'], .vehicle-price, .listing-price",
		},
	},
	SiteTypeMediaHubs: {
		siteType:  SiteTypeMediaHubs,
		linkTerms: []string{"video", "videos", "podcast", "episodes", "watch", "listen", "stream"},
		selectors: map[string]string{
			"site_media_content": "[itemtype*='VideoObject'], [itemtype*='PodcastEpisode'], .media-description, main",
		},
	},
	SiteTypeCrowdfunding: {
		siteType:  SiteTypeCrowdfunding,
		linkTerms: []string{"campaign", "campaigns", "fund", "funding", "invest", "investors", "backers"},
		selectors: map[string]string{
			"site_campaign_details": "[itemtype*='FundingScheme'], .campaign-story, .project-description, main",
		},
	},
	SiteTypeSoftwareCatalogs: {
		siteType:  SiteTypeSoftwareCatalogs,
		linkTerms: []string{"downloads", "download", "apps", "software", "releases", "changelog", "versions"},
		selectors: map[string]string{
			"site_software_details": "[itemtype*='SoftwareApplication'], .release-notes, .changelog, main",
		},
	},
	SiteTypeHelpCenters: {
		siteType:  SiteTypeHelpCenters,
		linkTerms: []string{"help", "support", "faq", "questions", "troubleshooting", "contact"},
		selectors: map[string]string{
			"site_support_content": "[itemtype*='FAQPage'], [itemtype*='Question'], .help-content, .support-article",
		},
	},
}

func strategyForSiteType(siteType SiteType) CrawlStrategy {
	if strategy, ok := crawlStrategies[siteType]; ok {
		return strategy
	}
	return siteStrategy{siteType: siteType}
}

func compileStrategySelectors(
	requestSelectors map[string]cascadia.Selector,
	strategy CrawlStrategy,
) (map[string]cascadia.Selector, error) {
	extractionSelectors := strategy.ExtractionSelectors()
	selectors := make(map[string]cascadia.Selector, len(requestSelectors)+len(extractionSelectors))
	for name, expression := range extractionSelectors {
		matcher, err := cascadia.Compile(expression)
		if err != nil {
			return nil, err
		}
		selectors[name] = matcher
	}
	for name, selector := range requestSelectors {
		selectors[name] = selector
	}
	return selectors, nil
}
