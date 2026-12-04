package crawler

type SiteType string

const (
	SiteTypeGeneric          SiteType = "generic"
	SiteTypeNewsEditorial    SiteType = "news_editorial"
	SiteTypeEcommerceRetail  SiteType = "ecommerce_retail"
	SiteTypeDocumentation    SiteType = "documentation_knowledge_base"
	SiteTypeSaaSCorporate    SiteType = "saas_corporate_marketing"
	SiteTypeDirectories      SiteType = "directories_listings"
	SiteTypeForums           SiteType = "forums_communities"
	SiteTypeGovernment       SiteType = "government_public_sector"
	SiteTypeJobBoards        SiteType = "job_boards_career_portals"
	SiteTypeRealEstate       SiteType = "real_estate_property_portals"
	SiteTypeTravelBooking    SiteType = "travel_hospitality_booking"
	SiteTypeEventTicketing   SiteType = "event_ticketing_platforms"
	SiteTypeAcademicResearch SiteType = "academic_research_preprints"
	SiteTypeLegalRegulatory  SiteType = "legal_regulatory_compliance"
	SiteTypeHealthcare       SiteType = "healthcare_medical_portals"
	SiteTypeFoodMenus        SiteType = "food_restaurant_menus"
	SiteTypeAutomotive       SiteType = "automotive_vehicle_marketplaces"
	SiteTypeMediaHubs        SiteType = "media_video_podcast_hubs"
	SiteTypeCrowdfunding     SiteType = "crowdfunding_investor_portals"
	SiteTypeSoftwareCatalogs SiteType = "software_downloads_app_catalogs"
	SiteTypeHelpCenters      SiteType = "help_centers_support_portals"

	SiteTypeMarketplace    SiteType = "marketplace"
	SiteTypeClassifieds    SiteType = "classifieds"
	SiteTypeDealsCoupons   SiteType = "deals_and_coupons"
	SiteTypeReviewsCompare SiteType = "reviews_and_comparison"
	SiteTypeBooking        SiteType = "booking_and_reservations"
	SiteTypeOnlineLearning SiteType = "online_learning_platform"
	SiteTypeVideoPlatform  SiteType = "video_platform"
	SiteTypeAudioPodcast   SiteType = "audio_and_podcast_platform"
	SiteTypePhotoGallery   SiteType = "photo_and_image_gallery"
	SiteTypeOnlineGames    SiteType = "online_games"
	SiteTypeSocialNetwork  SiteType = "social_network"
	SiteTypeQandA          SiteType = "question_and_answer"
	SiteTypeWiki           SiteType = "wiki_and_encyclopedia"
	SiteTypeCodeHosting    SiteType = "code_hosting"
	SiteTypeAPIPlatform    SiteType = "api_and_developer_platform"
	SiteTypeFileSharing    SiteType = "file_sharing_and_cloud_storage"
	SiteTypeOnlineTools    SiteType = "online_tool_and_calculator"
	SiteTypeSearchEngine   SiteType = "search_engine"
	SiteTypeDigitalLibrary SiteType = "digital_library_and_archive"
	SiteTypeNewsletter     SiteType = "newsletter"
	SiteTypeBlog           SiteType = "blog"
	SiteTypeSaaS           SiteType = "saas_corporate_marketing"
	SiteTypeCustomerPortal SiteType = "login_and_customer_portal"
	SiteTypePortfolio      SiteType = "portfolio_and_personal_website"
	SiteTypeLandingPage    SiteType = "landing_page_and_lead_generation"
	SiteTypeCorporate      SiteType = "corporate_and_business_website"
	SiteTypeParkedDomain   SiteType = "parked_or_for_sale_domain"
	SiteTypeComingSoon     SiteType = "coming_soon_or_under_construction"
	SiteTypeErrorPage      SiteType = "error_blocked_or_default_server_page"
)

type CrawlRequest struct {
	WebsiteURL string            `json:"website_url"`
	MaxPages   *int              `json:"max_pages,omitempty"`
	MaxDepth   *int              `json:"max_depth,omitempty"`
	Selectors  map[string]string `json:"selectors,omitempty"`
	RenderJS   bool              `json:"render_js,omitempty"`
}

type Link struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

type ClassificationSignals struct {
	PageTitle               string         `json:"page_title,omitempty"`
	MetaDescription         string         `json:"meta_description,omitempty"`
	OGTitle                 string         `json:"og_title,omitempty"`
	OGDescription           string         `json:"og_description,omitempty"`
	OGType                  string         `json:"og_type,omitempty"`
	Generator               string         `json:"generator,omitempty"`
	JSONLDScripts           []string       `json:"json_ld_scripts,omitempty"`
	JSONLDSchemaTypes       []string       `json:"json_ld_schema_types,omitempty"`
	MicrodataSchemaTypes    []string       `json:"microdata_schema_types,omitempty"`
	HeadingTexts            []string       `json:"heading_texts,omitempty"`
	FirstParagraphText      string         `json:"first_paragraph_text,omitempty"`
	MetaClassificationTerms []string       `json:"meta_classification_terms,omitempty"`
	URLClassificationTerms  []string       `json:"url_classification_terms,omitempty"`
	BodyClassificationTerms []string       `json:"body_classification_terms,omitempty"`
	ArticleCount            int            `json:"article_count"`
	PasswordInputCount      int            `json:"password_input_count"`
	ShoppingElements        map[string]int `json:"shopping_elements"`
	NavLinkTexts            []string       `json:"nav_link_texts,omitempty"`
	FooterLinkTexts         []string       `json:"footer_link_texts,omitempty"`
	HeaderLinkTexts         []string       `json:"header_link_texts,omitempty"`
	CTATexts                []string       `json:"cta_texts,omitempty"`
	URLPathPatterns         []string       `json:"url_path_patterns,omitempty"`
}

type SavedClassificationRequest struct {
	WebsiteURL string                `json:"website_url"`
	BodyText   string                `json:"body_text,omitempty"`
	Signals    ClassificationSignals `json:"signals"`
}

type SavedClassificationResult struct {
	SiteType      SiteType `json:"site_type"`
	WebsiteTopics []string `json:"website_topics"`
}

type SavedClassificationBatchItem struct {
	WebsiteID string `json:"website_id"`
	SavedClassificationRequest
}

type SavedClassificationBatchRequest struct {
	Sites []SavedClassificationBatchItem `json:"sites"`
}

type SavedClassificationBatchResult struct {
	WebsiteID     string   `json:"website_id"`
	SiteType      SiteType `json:"site_type"`
	WebsiteTopics []string `json:"website_topics"`
}

type SavedClassificationBatchResponse struct {
	Websites []SavedClassificationBatchResult `json:"websites"`
}

type Page struct {
	URL                   string                 `json:"url"`
	StatusCode            int                    `json:"status_code,omitempty"`
	RenderingMode         string                 `json:"rendering_mode,omitempty"`
	Error                 string                 `json:"error,omitempty"`
	Title                 string                 `json:"title"`
	MetaDescription       string                 `json:"meta_description"`
	Language              string                 `json:"language,omitempty"`
	Headings              []string               `json:"headings"`
	CanonicalURL          string                 `json:"canonical_url,omitempty"`
	Text                  string                 `json:"text"`
	Links                 []Link                 `json:"links"`
	Selected              map[string]string      `json:"selected,omitempty"`
	ClassificationSignals *ClassificationSignals `json:"classification_signals,omitempty"`
}

type CrawlResult struct {
	WebsiteURL     string      `json:"website_url"`
	SiteType       SiteType    `json:"site_type"`
	WebsiteTopics  []string    `json:"website_topics"`
	Language       string      `json:"language,omitempty"`
	HomePageURL    *string     `json:"home_page_url"`
	HomeContent    *string     `json:"home_content"`
	AboutPageURL   *string     `json:"about_page_url"`
	AboutContent   *string     `json:"about_content"`
	BlogPageURL    *string     `json:"blog_page_url"`
	BlogContent    *string     `json:"blog_content"`
	ServicePageURL *string     `json:"service_page_url"`
	ServiceContent *string     `json:"service_content"`
	ContactPageURL *string     `json:"contact_page_url"`
	ContactContent *string     `json:"contact_content"`
	GoalsPageURL   *string     `json:"goals_page_url"`
	GoalsContent   *string     `json:"goals_content"`
	Emails         []string    `json:"emails"`
	SocialLinks    []string    `json:"social_links"`
	Phones         []string    `json:"phones"`
	CompanyLinks   [][2]string `json:"company_links"`
	Pages          []Page      `json:"pages"`
	RenderingMode  string      `json:"rendering_mode"`
	MaxPages       int         `json:"max_pages"`
	MaxDepth       int         `json:"max_depth"`
	Truncated      bool        `json:"crawl_truncated"`
}

type FetchedPage struct {
	URL           string
	StatusCode    int
	ContentType   string
	Body          []byte
	RenderingMode string
}
