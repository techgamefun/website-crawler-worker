package crawler

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/PuerkitoBio/goquery"
)

// ---------------------------------------------------------------------------
// Tuning
// ---------------------------------------------------------------------------
const (
	wURL           = 4
	wTitle         = 4
	wBody          = 1
	wLink          = 2
	wSchema        = 16
	wOG            = 5
	wPlatform      = 8
	wNegative      = 5
	wHostHint      = 18
	wSubdomainHint = 8

	maxTitleScore    = 20
	maxBodyScore     = 12
	maxLinkScore     = 12
	maxNegativeScore = 15

	minTypeScore       = 9  // below this -> SiteTypeGeneric
	confidentTypeScore = 16 // above this a close runner-up is tolerated
	trustedTypeScore   = 16 // at or above this a single strong evidence category is enough
	minEvidenceKinds   = 2  // distinct kinds of evidence (url/title/link/schema/...)

	maxFingerprintBytes = 1_500_000
	maxTextChars        = 40_000
)

type siteTypeRule struct {
	siteType      SiteType
	urlTerms      []string // hostname + path words
	titleTerms    []string // <title>, meta description, og tags, keywords, headings
	bodyTerms     []string // main content text (weak signal)
	linkTerms     []string // internal link paths, link text, button text
	schemaTypes   []string // JSON-LD / microdata / RDFa types, lowercase no spaces
	ogTypes       []string // og:type values
	platforms     []string // lowercase substrings of generator meta / raw HTML
	negativeTerms []string // evidence AGAINST this type
	boost         func(*typeSignals) int
}

// TypeResult is returned by ClassifyDetailed so you can log/tune decisions.
type TypeResult struct {
	Type          SiteType
	Score         int
	Confidence    float64
	RunnerUp      SiteType
	RunnerUpScore int
}

type WebsiteTypeClassifier struct{}

// typeSignals holds everything extracted from a page once.
type typeSignals struct {
	rawHost, rawPath string
	urlWords         string // padded + normalized
	titleWords       string
	bodyWords        string // main content only
	fullWords        string // whole body incl. nav/footer
	linkWords        string
	schemaTypes      map[string]struct{}
	ogType           string
	platformText     string

	wordCount      int
	internalLinks  int
	articles       int
	times          int
	videos         int
	audios         int
	forms          int
	fieldInputs    int
	searchInputs   int
	passwordInputs int
	fileInputs     int
	canvases       int
	codeBlocks     int
	images         int
	priceCount     int
	hasFeed        bool
}

// ---------------------------------------------------------------------------
// Rules. Order = tie-break priority (more specific types first).
// ---------------------------------------------------------------------------
var siteTypeRules = []siteTypeRule{
	{
		siteType:      SiteTypeEcommerceRetail,
		urlTerms:      []string{"shop", "store", "shopping", "products", "cart", "checkout", "buy", "boutique"},
		titleTerms:    []string{"online store", "shop online", "shop now", "buy online", "official store", "free shipping", "online shopping"},
		bodyTerms:     []string{"add to cart", "add to bag", "buy now", "shopping cart", "free shipping", "in stock", "out of stock", "sku", "size guide", "view cart", "return policy", "estimated delivery"},
		linkTerms:     []string{"cart", "basket", "checkout", "wishlist", "track order", "shipping returns", "collections", "add to cart", "my account"},
		schemaTypes:   []string{"product", "offer", "aggregateoffer", "productgroup"},
		ogTypes:       []string{"product", "product.item", "product.group"},
		platforms:     []string{"cdn.shopify.com", "wp-content/plugins/woocommerce", "magento", "bigcommerce", "prestashop", "opencart", "ecwid", "snipcart", "shopware", "volusion", "sqs-add-to-cart"},
		negativeTerms: []string{"api reference", "developer documentation", "research paper", "peer reviewed"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.priceCount >= 5 && (s.images >= 8 || linkHas(s, "cart", "basket", "checkout")) {
				b += 4
			}
			if s.priceCount >= 15 {
				b += 3
			}
			return b
		},
	},
	{
		siteType:   SiteTypeMarketplace,
		urlTerms:   []string{"marketplace", "sellers", "vendors", "market"},
		titleTerms: []string{"online marketplace", "buy and sell", "multi vendor", "sell on", "millions of sellers", "handmade marketplace", "sell your"},
		bodyTerms:  []string{"become a seller", "sold by", "seller rating", "start selling", "seller dashboard", "ships from", "multiple vendors", "vendor", "sell on", "seller"},
		linkTerms:  []string{"become a seller", "seller center", "start selling", "sell with us", "vendors", "sell"},
		platforms:  []string{"dokan", "wcfm", "wc-vendors", "sharetribe", "mirakl"},
	},
	{
		siteType:   SiteTypeClassifieds,
		urlTerms:   []string{"classifieds", "classified", "ads", "adverts", "craigslist"},
		titleTerms: []string{"classified ads", "free classifieds", "post free ads", "local classifieds", "second hand", "used items for sale", "buy and sell"},
		bodyTerms:  []string{"post an ad", "post free ad", "post your ad", "ad id", "reply to ad", "contact seller", "report this ad", "negotiable", "mark as sold", "safety tips", "posted days ago"},
		linkTerms:  []string{"post ad", "post an ad", "post free ad", "my ads", "safety tips"},
		platforms:  []string{"osclass", "classipress", "flynax", "oc-content"},
	},
	{
		siteType:   SiteTypeDealsCoupons,
		urlTerms:   []string{"coupons", "coupon", "deals", "promo", "discounts", "vouchers", "cashback", "freebies"},
		titleTerms: []string{"coupons", "promo codes", "discount codes", "coupon codes", "vouchers", "best deals", "cashback", "daily deals", "verified coupons", "save money"},
		bodyTerms:  []string{"get code", "show code", "copy code", "coupon code", "promo code", "discount code", "redeem", "get deal", "save up to", "deal expired", "offer ends", "verified", "used today"},
		linkTerms:  []string{"coupons", "deals", "cashback", "promo codes", "todays deals", "stores"},
	},
	{
		siteType:      SiteTypeReviewsCompare,
		urlTerms:      []string{"reviews", "review", "compare", "comparison", "versus", "best", "ratings", "rankings", "alternatives"},
		titleTerms:    []string{"reviews", "product reviews", "compare prices", "our top picks", "expert reviews", "user reviews", "ratings and reviews", "alternatives to", "buyer s guide", "best of", "vs"},
		bodyTerms:     []string{"our top picks", "pros and cons", "verdict", "how we test", "buying guide", "we tested", "our verdict", "price comparison", "best overall", "best budget", "editor s choice", "may earn a commission", "affiliate links"},
		linkTerms:     []string{"reviews", "compare", "best", "buying guides", "top"},
		schemaTypes:   []string{"review", "criticreview", "reviewnewsarticle"},
		negativeTerms: []string{"add to cart", "shopping cart"},
	},
	{
		siteType:    SiteTypeBooking,
		urlTerms:    []string{"booking", "book", "reserve", "reservations", "appointments", "hotels", "flights", "schedule", "tours"},
		titleTerms:  []string{"book online", "online booking", "book now", "reservations", "book appointments", "book hotels", "book a table", "book a tour", "check availability", "schedule an appointment", "cheap flights"},
		bodyTerms:   []string{"check availability", "book now", "reserve now", "select dates", "check in", "check out", "per night", "available times", "book an appointment", "select a time", "booking confirmation", "cancellation policy", "passengers", "departure", "guests"},
		linkTerms:   []string{"book now", "reservations", "my bookings", "manage booking", "availability", "appointments", "schedule"},
		schemaTypes: []string{"hotel", "resort", "lodgingbusiness", "vacationrental", "flight", "reservation", "lodgingreservation", "foodestablishmentreservation", "touristtrip"},
		platforms:   []string{"calendly", "acuityscheduling", "simplybook", "setmore", "fareharbor", "rezdy", "beds24", "cloudbeds", "opentable", "resy.com", "booksy", "mindbodyonline", "bookingkit"},
	},
	{
		siteType:    SiteTypeEventTicketing,
		urlTerms:    []string{"tickets", "ticket", "events", "concerts", "festivals", "ticketing"},
		titleTerms:  []string{"buy tickets", "event tickets", "tickets for", "upcoming events", "concert tickets", "live events", "get tickets", "official tickets", "ticket sales"},
		bodyTerms:   []string{"buy tickets", "get tickets", "doors open", "upcoming events", "box office", "sold out", "ticket types", "general admission", "seat map", "venue", "e ticket", "event details", "resale"},
		linkTerms:   []string{"tickets", "buy tickets", "my tickets", "venues", "events", "calendar"},
		schemaTypes: []string{"event", "musicevent", "sportsevent", "theaterevent", "festival", "exhibitionevent"},
		platforms:   []string{"eventbrite", "ticketmaster", "tickettailor", "ticketleap", "etix", "eventix"},
	},
	{
		siteType:      SiteTypeJobBoards,
		urlTerms:      []string{"jobs", "job", "careers", "vacancies", "employment", "hiring", "recruitment"},
		titleTerms:    []string{"job board", "find a job", "search jobs", "job search", "job openings", "career opportunities", "hiring now", "remote jobs", "post a job", "jobs near"},
		bodyTerms:     []string{"search jobs", "apply now", "job openings", "post a job", "job alerts", "browse jobs", "upload your resume", "job description", "easy apply", "full time", "part time", "job seekers", "employers"},
		linkTerms:     []string{"jobs", "post a job", "employers", "job seekers", "apply", "resume", "companies", "salaries"},
		schemaTypes:   []string{"jobposting"},
		negativeTerms: []string{"add to cart"},
	},
	{
		siteType:    SiteTypeCrowdfunding,
		urlTerms:    []string{"donate", "donation", "fundraising", "fundraiser", "crowdfunding", "campaigns", "giving"},
		titleTerms:  []string{"crowdfunding platform", "fundraising platform", "donate now", "make a donation", "raise money", "start a fundraiser", "back this project", "fund your project", "online fundraising", "give today"},
		bodyTerms:   []string{"donate now", "make a donation", "raised of", "backers", "pledge", "back this project", "donors", "start a campaign", "tax deductible", "every donation", "give monthly", "days left", "recurring donation", "donate today"},
		linkTerms:   []string{"donate", "give", "start a campaign", "fundraise", "pledge", "support us"},
		schemaTypes: []string{"donateaction", "fundingscheme"},
		platforms:   []string{"givewp", "donorbox", "gofundme", "classy.org", "networkforgood", "givebutter", "justgiving", "kickstarter", "indiegogo"},
	},
	{
		siteType:    SiteTypeOnlineLearning,
		urlTerms:    []string{"courses", "course", "learn", "elearning", "lms", "training", "classes", "masterclass", "academy"},
		titleTerms:  []string{"online courses", "learn online", "e learning", "online learning platform", "take courses", "video courses", "online classes", "certification courses", "enroll now", "free courses"},
		bodyTerms:   []string{"enroll now", "enrol now", "start learning", "course curriculum", "lessons", "instructor", "certificate of completion", "lifetime access", "self paced", "quizzes", "students enrolled", "learning path", "course outline", "assignments", "modules"},
		linkTerms:   []string{"courses", "catalog", "my courses", "enroll", "instructors", "learning paths", "certificates"},
		schemaTypes: []string{"course", "courseinstance"},
		platforms:   []string{"moodle", "learndash", "lifterlms", "teachable", "thinkific", "kajabi", "instructure", "tutor-lms", "open edx", "podia"},
	},
	{
		siteType:    SiteTypeVideoPlatform,
		urlTerms:    []string{"video", "videos", "watch", "tube", "stream", "movies", "clips", "vod"},
		titleTerms:  []string{"watch videos", "watch online", "video sharing", "streaming platform", "watch movies", "free videos", "live stream", "video library", "stream movies", "watch now", "tv shows"},
		bodyTerms:   []string{"watch now", "subscribe", "views", "episodes", "watch later", "live now", "up next", "autoplay", "subscribers", "season", "trailer", "add to playlist"},
		linkTerms:   []string{"watch", "videos", "channels", "playlists", "live", "trending", "subscriptions", "movies", "tv shows"},
		schemaTypes: []string{"videoobject", "movie", "tvseries", "tvepisode", "broadcastevent"},
		ogTypes:     []string{"video", "video.movie", "video.other", "video.tv_show", "video.episode"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.videos >= 1 {
				b += 3
			}
			if s.videos >= 5 {
				b += 2
			}
			return b
		},
	},
	{
		siteType:    SiteTypeAudioPodcast,
		urlTerms:    []string{"podcast", "podcasts", "audio", "radio", "listen", "fm"},
		titleTerms:  []string{"podcast", "listen online", "stream music", "internet radio", "listen to podcasts", "audio streaming", "music streaming", "episodes"},
		bodyTerms:   []string{"listen now", "apple podcasts", "spotify", "episodes", "listen on", "play episode", "tracks", "playlist", "show notes", "download episode", "transcript", "new episode", "hosted by", "rss feed"},
		linkTerms:   []string{"podcast", "episodes", "listen", "playlists", "artists", "albums", "rss", "subscribe"},
		schemaTypes: []string{"podcastseries", "podcastepisode", "audioobject", "musicrecording", "musicalbum", "musicplaylist", "radiostation"},
		ogTypes:     []string{"music.song", "music.album", "music.playlist", "music.radio_station"},
		boost: func(s *typeSignals) int {
			if s.audios >= 1 {
				return 3
			}
			return 0
		},
	},
	{
		siteType:    SiteTypePhotoGallery,
		urlTerms:    []string{"photos", "gallery", "galleries", "images", "pictures", "wallpapers", "stock"},
		titleTerms:  []string{"photo gallery", "image gallery", "stock photos", "free images", "wallpapers", "photo sharing", "royalty free", "free stock photos", "picture gallery"},
		bodyTerms:   []string{"download image", "royalty free", "stock photos", "upload photos", "photo sharing", "free to use", "hd wallpapers", "view full size", "photo credit", "high resolution", "share your photos"},
		linkTerms:   []string{"photos", "collections", "gallery", "upload", "explore", "images", "wallpapers"},
		schemaTypes: []string{"imagegallery", "imageobject", "photograph"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.images >= 30 {
				b += 3
			}
			if s.images >= 60 {
				b += 2
			}
			return b
		},
	},
	{
		siteType:    SiteTypeOnlineGames,
		urlTerms:    []string{"games", "game", "play", "arcade", "minigames", "puzzle"},
		titleTerms:  []string{"play online", "free online games", "play games", "browser games", "play for free", "online game", "arcade games", "multiplayer game", "play now", "html5 games", "unblocked games"},
		bodyTerms:   []string{"play now", "play online", "free games", "game controls", "multiplayer", "high scores", "leaderboard", "how to play", "new games", "popular games", "fullscreen", "arrow keys", "wasd", "loading game"},
		linkTerms:   []string{"games", "play", "new games", "popular", "leaderboard", "top games"},
		schemaTypes: []string{"videogame", "game"},
		boost: func(s *typeSignals) int {
			if s.canvases >= 1 {
				return 3
			}
			return 0
		},
	},
	{
		siteType:      SiteTypeSocialNetwork,
		urlTerms:      []string{"social", "network", "friends", "connect"},
		titleTerms:    []string{"social network", "connect with friends", "share what s new", "join the conversation", "social media platform", "sign up to see"},
		bodyTerms:     []string{"followers", "following", "friends", "what s on your mind", "trending", "timeline", "news feed", "follow", "notifications"},
		linkTerms:     []string{"followers", "friends", "profile", "notifications", "messages", "explore", "trending", "feed"},
		schemaTypes:   []string{"socialmediaposting", "profilepage"},
		platforms:     []string{"mastodon", "pleroma", "elgg", "buddypress", "mightynetworks"},
		negativeTerms: []string{"add to cart"},
	},
	{
		siteType:    SiteTypeQandA,
		urlTerms:    []string{"questions", "answers", "ask", "qa", "stackexchange", "overflow", "quora"},
		titleTerms:  []string{"questions and answers", "ask a question", "q a", "community answers", "top questions"},
		bodyTerms:   []string{"ask question", "upvote", "accepted answer", "asked", "answered", "viewed", "votes", "top answers", "related questions", "your answer"},
		linkTerms:   []string{"questions", "ask question", "tags", "users", "unanswered", "badges"},
		schemaTypes: []string{"qapage", "question", "answer"},
		platforms:   []string{"question2answer", "answerhub", "stackexchange", "askbot"},
	},
	{
		siteType:    SiteTypeForums,
		urlTerms:    []string{"forum", "forums", "community", "discuss", "board", "threads", "boards"},
		titleTerms:  []string{"forum", "discussion board", "community forum", "message board", "join the discussion", "discussion forum"},
		bodyTerms:   []string{"replies", "views", "threads", "posts", "members online", "new topics", "latest posts", "reply to thread", "start a new thread", "registered members", "forum rules", "last post", "pinned", "sticky", "mark forums read"},
		linkTerms:   []string{"forum", "forums", "new posts", "members", "memberlist", "search forums", "threads", "unread"},
		schemaTypes: []string{"discussionforumposting"},
		platforms:   []string{"phpbb", "vbulletin", "xenforo", "discourse", "invision community", "ipboard", "mybb", "simple machines", "flarum", "nodebb", "vanilla forums"},
	},
	{
		siteType:   SiteTypeWiki,
		urlTerms:   []string{"wiki", "wikipedia", "encyclopedia", "fandom", "wikia"},
		titleTerms: []string{"wiki", "encyclopedia", "free encyclopedia", "wiki page"},
		bodyTerms:  []string{"from wikipedia", "edit this page", "view history", "page history", "recent changes", "special pages", "what links here", "retrieved from", "see also", "external links", "jump to navigation", "categories"},
		linkTerms:  []string{"view history", "recent changes", "random page", "special pages", "what links here", "talk"},
		platforms:  []string{"mediawiki", "dokuwiki", "wikidot", "moinmoin", "tiddlywiki", "bookstack"},
	},
	{
		siteType:    SiteTypeCodeHosting,
		urlTerms:    []string{"github", "gitlab", "bitbucket", "git", "repo", "repository", "codeberg"},
		titleTerms:  []string{"repository", "code hosting", "git repository", "source code hosting", "build software together"},
		bodyTerms:   []string{"pull requests", "commits", "branches", "clone", "fork", "readme", "stars", "merge request", "contributors", "releases", "watchers"},
		linkTerms:   []string{"pull requests", "issues", "commits", "branches", "releases", "fork", "actions", "insights", "tags"},
		schemaTypes: []string{"softwaresourcecode"},
		platforms:   []string{"gitlab", "gitea", "gogs", "sourcehut", "bitbucket", "octolytics"},
	},
	{
		siteType:    SiteTypeDocumentation,
		urlTerms:    []string{"docs", "documentation", "manual", "reference", "guide", "handbook"},
		titleTerms:  []string{"documentation", "docs", "developer documentation", "technical reference", "api guide", "user guide", "reference manual", "getting started"},
		bodyTerms:   []string{"getting started", "installation", "quickstart", "quick start", "tutorial", "api reference", "changelog", "table of contents", "edit this page", "on this page", "previous next", "search docs", "version", "prerequisites", "example usage"},
		linkTerms:   []string{"docs", "documentation", "reference", "guides", "tutorials", "changelog", "installation", "quickstart"},
		schemaTypes: []string{"techarticle", "apireference"},
		platforms:   []string{"docusaurus", "mkdocs", "readthedocs", "sphinx", "gitbook", "vuepress", "vitepress", "docsify", "swagger-ui", "redoc", "mintlify", "readme.io", "nextra", "starlight", "javadoc", "doxygen"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.codeBlocks >= 2 {
				b += 2
			}
			if s.codeBlocks >= 5 {
				b += 4
			}
			return b
		},
	},
	{
		siteType:    SiteTypeAPIPlatform,
		urlTerms:    []string{"api", "developers", "developer", "dev"},
		titleTerms:  []string{"api platform", "developer platform", "rest api", "build with our api", "developer tools", "sdk", "api for"},
		bodyTerms:   []string{"api key", "api keys", "rate limits", "sdks", "webhooks", "endpoints", "curl", "oauth", "get your api key", "sandbox", "json response", "request id"},
		linkTerms:   []string{"api", "api reference", "sdk", "developers", "get api key", "status", "docs"},
		schemaTypes: []string{"webapi", "apireference"},
		boost: func(s *typeSignals) int {
			if s.codeBlocks >= 2 && linkHas(s, "api", "api reference", "sdk") {
				return 3
			}
			return 0
		},
	},
	{
		siteType:    SiteTypeHelpCenters,
		urlTerms:    []string{"help", "support", "faq", "faqs", "kb", "knowledge", "helpdesk", "helpcenter"},
		titleTerms:  []string{"help center", "support center", "knowledge base", "frequently asked questions", "how can we help", "customer support", "help and support", "search our help"},
		bodyTerms:   []string{"how can we help", "contact support", "submit a request", "search articles", "was this article helpful", "popular articles", "browse by topic", "still need help", "troubleshooting", "support ticket", "open a ticket"},
		linkTerms:   []string{"contact support", "submit a request", "faq", "articles", "my tickets", "community"},
		schemaTypes: []string{"faqpage"},
		platforms:   []string{"zendesk", "zdassets", "freshdesk", "helpscout", "helpjuice", "document360", "kayako", "desk.com"},
	},
	{
		siteType:    SiteTypeSoftwareCatalogs,
		urlTerms:    []string{"download", "downloads", "software", "apps", "appstore", "freeware", "apk"},
		titleTerms:  []string{"free download", "software downloads", "download software", "download apk", "app download", "app store", "latest version", "download free"},
		bodyTerms:   []string{"download now", "latest version", "version history", "system requirements", "free download", "file size", "changelog", "release notes", "supported platforms", "download for windows", "download for mac", "freeware"},
		linkTerms:   []string{"download", "downloads", "changelog", "release notes", "system requirements", "latest version"},
		schemaTypes: []string{"softwareapplication", "mobileapplication"},
	},
	{
		siteType:      SiteTypeFileSharing,
		urlTerms:      []string{"drive", "cloud", "storage", "upload", "share", "transfer", "filehosting", "dropbox"},
		titleTerms:    []string{"file sharing", "cloud storage", "upload and share", "send large files", "free file hosting", "secure file transfer", "file transfer", "share files", "cloud drive", "online storage"},
		bodyTerms:     []string{"upload files", "drag and drop", "drop files here", "share a link", "secure transfer", "file size limit", "send files", "expires in", "download link", "get link", "store and share"},
		linkTerms:     []string{"upload", "my files", "shared", "transfer"},
		negativeTerms: []string{"add to cart"},
		boost: func(s *typeSignals) int {
			if s.fileInputs >= 1 {
				return 6
			}
			return 0
		},
	},
	{
		siteType:    SiteTypeOnlineTools,
		urlTerms:    []string{"tool", "tools", "calculator", "converter", "generator", "checker", "tester", "maker"},
		titleTerms:  []string{"free online tool", "online calculator", "online converter", "generator", "checker", "free tool", "online editor", "free online"},
		bodyTerms:   []string{"enter your", "paste your", "click to convert", "calculate", "convert", "copy result", "upload your file", "free to use", "no registration", "no sign up", "download result", "drag and drop"},
		linkTerms:   []string{"tools", "all tools", "calculator", "converters", "generators"},
		schemaTypes: []string{"webapplication"},
		boost: func(s *typeSignals) int {
			if s.wordCount < 1500 && s.fieldInputs >= 2 {
				return 3
			}
			return 0
		},
	},
	{
		siteType:      SiteTypeSearchEngine,
		urlTerms:      []string{"search", "find", "lookup", "query"},
		titleTerms:    []string{"search engine", "web search", "search the web", "private search", "search results", "search everything", "find anything"},
		bodyTerms:     []string{"search the web", "search results", "did you mean", "related searches", "advanced search", "privacy search", "results for", "people also ask", "safe search", "search settings"},
		linkTerms:     []string{"images", "maps", "news", "videos", "settings", "advanced search", "preferences"},
		schemaTypes:   []string{"searchresultspage"},
		negativeTerms: []string{"add to cart"},
		boost: func(s *typeSignals) int {
			if s.wordCount < 300 && s.searchInputs >= 1 {
				return 4
			}
			return 0
		},
	},
	{
		siteType:    SiteTypeAcademicResearch,
		urlTerms:    []string{"research", "papers", "preprints", "scholar", "academic", "journal", "journals", "arxiv", "thesis", "dissertations"},
		titleTerms:  []string{"research papers", "scientific publications", "open access journal", "preprint server", "academic journal", "scholarly articles", "institutional repository", "peer reviewed journal", "conference proceedings", "call for papers"},
		bodyTerms:   []string{"abstract", "doi", "peer reviewed", "preprint", "cited by", "submit manuscript", "submit a paper", "issn", "volume issue", "open access", "corresponding author", "impact factor", "editorial board", "journal of"},
		linkTerms:   []string{"for authors", "editorial board", "current issue", "archive", "issues", "volumes", "about the journal", "submit"},
		schemaTypes: []string{"scholarlyarticle", "medicalscholarlyarticle", "thesis", "periodical", "publicationissue", "publicationvolume"},
		platforms:   []string{"citation_title", "citation_doi", "open journal systems", "dspace", "eprints", "dataverse"},
	},
	{
		siteType:    SiteTypeDigitalLibrary,
		urlTerms:    []string{"library", "libraries", "archive", "archives", "ebooks", "collections", "gutenberg"},
		titleTerms:  []string{"digital library", "online library", "free ebooks", "online archive", "digital archive", "library catalog", "read online", "free books", "open library", "public domain"},
		bodyTerms:   []string{"read online", "borrow", "download pdf", "public domain", "library catalog", "search the catalog", "browse collections", "call number", "digital collections", "full text", "digitized", "isbn", "rare books"},
		linkTerms:   []string{"catalog", "collections", "borrow", "authors", "subjects", "my library"},
		schemaTypes: []string{"library", "digitaldocument", "archivecomponent", "archiveorganization"},
	},
	{
		siteType:   SiteTypeNewsletter,
		urlTerms:   []string{"newsletter", "substack", "digest"},
		titleTerms: []string{"newsletter", "subscribe to", "weekly newsletter", "join readers", "email newsletter", "delivered to your inbox"},
		bodyTerms:  []string{"subscribe", "subscribers", "newsletter", "unsubscribe", "paid subscribers", "read the latest issue", "delivered to your inbox", "inbox", "free subscription"},
		linkTerms:  []string{"subscribe", "archive", "sign in"},
		platforms:  []string{"substack", "beehiiv", "buttondown", "convertkit"},
	},
	{
		siteType:      SiteTypeNewsEditorial,
		urlTerms:      []string{"news", "times", "daily", "herald", "gazette", "tribune", "press", "magazine", "post", "journal"},
		titleTerms:    []string{"breaking news", "latest news", "top stories", "news publication", "online magazine", "newsroom", "news today", "world news", "headlines"},
		bodyTerms:     []string{"breaking news", "latest news", "top stories", "newsroom", "editorial team", "opinion", "reporter", "correspondent", "published", "updated", "subscribe", "advertisement", "read more", "related stories"},
		linkTerms:     []string{"world", "politics", "business", "sports", "opinion", "latest", "news", "editorial", "subscribe"},
		schemaTypes:   []string{"newsarticle", "reportagenewsarticle", "analysisnewsarticle", "newsmediaorganization", "liveblogposting"},
		ogTypes:       []string{"article"},
		negativeTerms: []string{"add to cart", "shop now"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.articles >= 6 {
				b += 3
			}
			if s.times >= 6 {
				b += 3
			}
			if s.hasFeed {
				b += 2
			}
			return b
		},
	},
	{
		siteType:      SiteTypeBlog,
		urlTerms:      []string{"blog", "blogs", "diary", "stories", "posts", "weblog", "journal"},
		titleTerms:    []string{"blog", "personal blog", "my blog", "thoughts on", "welcome to my blog", "latest posts"},
		bodyTerms:     []string{"read more", "posted by", "posted on", "leave a comment", "leave a reply", "share this post", "tags", "related posts", "recent posts", "archives", "written by", "categories", "continue reading"},
		linkTerms:     []string{"blog", "archives", "category", "tag", "categories", "about me", "recent posts"},
		schemaTypes:   []string{"blogposting", "blog"},
		ogTypes:       []string{"article"},
		platforms:     []string{"blogger", "blogspot.com", "typepad", "tumblr", "ghost.io", "content=\"ghost", "hashnode"},
		negativeTerms: []string{"add to cart", "shopping cart"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.articles >= 2 {
				b += 2
			}
			if s.times >= 2 {
				b += 2
			}
			if s.hasFeed {
				b += 3
			}
			return b
		},
	},
	{
		siteType:      SiteTypeSaaS,
		urlTerms:      []string{"saas", "app", "software", "platform", "cloud", "dashboard"},
		titleTerms:    []string{"software platform", "all in one platform", "cloud software", "business software", "saas", "automate your", "streamline your", "project management software", "crm software", "platform for teams", "manage your"},
		bodyTerms:     []string{"start free trial", "book a demo", "request a demo", "get started free", "free trial", "no credit card required", "pricing plans", "per user per month", "integrations", "enterprise plan", "sign up free", "cancel anytime", "trusted by teams", "soc 2", "billed annually"},
		linkTerms:     []string{"pricing", "sign up", "log in", "login", "demo", "request demo", "integrations", "features", "customers", "get started", "free trial", "changelog", "security"},
		schemaTypes:   []string{"softwareapplication", "webapplication"},
		negativeTerms: []string{"add to cart", "add to bag", "shopping cart"},
		boost: func(s *typeSignals) int {
			b := 0
			if linkHas(s, "pricing") && linkHas(s, "log in", "login", "sign in", "sign up", "get started") {
				b += 5
			}
			if linkHas(s, "request demo", "book a demo", "demo") {
				b += 2
			}
			if linkHas(s, "integrations") && linkHas(s, "features") {
				b += 2
			}
			return b
		},
	},
	{
		siteType:      SiteTypeCustomerPortal,
		urlTerms:      []string{"login", "signin", "portal", "account", "accounts", "auth", "sso", "myaccount", "members", "client"},
		titleTerms:    []string{"login", "log in", "sign in", "customer portal", "member login", "client portal", "secure login", "employee portal", "account login", "patient portal", "student portal"},
		bodyTerms:     []string{"forgot password", "forgot your password", "remember me", "sign in to your account", "username", "password", "log in to your account", "secure login", "create an account", "reset password", "keep me signed in", "two factor", "enter your credentials"},
		linkTerms:     []string{"forgot password", "reset password", "register", "create account"},
		negativeTerms: []string{"add to cart", "latest news"},
		boost: func(s *typeSignals) int {
			if s.passwordInputs >= 1 && s.wordCount < 350 {
				return 8
			}
			if s.passwordInputs >= 1 && s.wordCount < 900 {
				return 4
			}
			return 0
		},
	},
	{
		siteType:    SiteTypeDirectories,
		urlTerms:    []string{"directory", "directories", "listings", "providers", "yellowpages", "businesses", "companies"},
		titleTerms:  []string{"business directory", "find local", "directory of", "browse listings", "yellow pages", "top rated", "compare providers", "search directory", "near you"},
		bodyTerms:   []string{"add your business", "add listing", "submit your site", "claim this listing", "browse by category", "find a provider", "search listings", "add a listing", "claim your business", "list your business", "results found", "near me"},
		linkTerms:   []string{"add listing", "categories", "submit", "claim", "directory", "browse", "add your business", "locations"},
		schemaTypes: []string{"itemlist"},
		platforms:   []string{"geodirectory", "directorist", "listingpro", "brilliant directories", "hivepress"},
	},
	{
		siteType:      SiteTypePortfolio,
		urlTerms:      []string{"portfolio", "resume", "cv", "folio", "personal"},
		titleTerms:    []string{"portfolio", "personal website", "my portfolio", "my work", "hi i m", "i m a", "freelance", "available for hire", "curriculum vitae", "designer portfolio", "developer portfolio"},
		bodyTerms:     []string{"my work", "selected work", "hire me", "get in touch", "about me", "let s work together", "my skills", "case studies", "available for freelance", "contact me", "my projects", "download resume", "download cv", "i am a", "currently working"},
		linkTerms:     []string{"portfolio", "projects", "resume", "cv", "work", "hire me", "case studies", "about"},
		schemaTypes:   []string{"person", "profilepage"},
		ogTypes:       []string{"profile"},
		negativeTerms: []string{"add to cart", "pricing", "request a quote"},
	},
	{
		siteType:   SiteTypeLandingPage,
		urlTerms:   []string{"lp", "landing", "promo", "offer", "campaign", "signup"},
		titleTerms: []string{"get started free", "sign up now", "limited time offer", "claim your", "download your free", "join the waitlist", "free guide", "free ebook", "free webinar", "register now", "book your free"},
		bodyTerms:  []string{"sign up now", "limited time", "claim your", "enter your email", "get instant access", "join the waitlist", "free ebook", "download the guide", "register now", "no spam", "unsubscribe at any time", "spots left", "money back guarantee", "get started today"},
		linkTerms:  []string{"sign up", "get started", "register"},
		boost: func(s *typeSignals) int {
			b := 0
			if s.forms >= 1 && s.internalLinks <= 12 && s.wordCount < 1500 {
				b += 4
			}
			if s.forms >= 1 && s.internalLinks <= 5 {
				b += 2
			}
			return b
		},
	},
	{
		siteType:      SiteTypeCorporate,
		urlTerms:      []string{"company", "corp", "corporation", "inc", "ltd", "group", "solutions", "services", "global", "industries", "consulting", "agency", "partners", "llc"},
		titleTerms:    []string{"about us", "our company", "our services", "leading provider", "trusted partner", "official website", "company overview", "our mission", "solutions for business", "professional services"},
		bodyTerms:     []string{"about us", "our services", "our team", "our mission", "our values", "contact us", "request a quote", "get a quote", "leading provider", "years of experience", "our clients", "our customers", "our story", "why choose us", "free consultation", "all rights reserved"},
		linkTerms:     []string{"about", "about us", "services", "contact", "contact us", "our team", "careers", "clients", "solutions", "industries", "leadership", "investors"},
		schemaTypes:   []string{"corporation", "professionalservice", "localbusiness"},
		negativeTerms: []string{"add to cart", "shopping cart"},
	},
}

// ---------------------------------------------------------------------------
// Host / subdomain priors: strong, cheap and very accurate for known sites.
// ---------------------------------------------------------------------------
var exactHostHintGroups = []struct {
	t     SiteType
	hosts []string
}{
	{SiteTypeSearchEngine, []string{"google.com", "bing.com", "duckduckgo.com", "baidu.com", "yandex.com", "ecosia.org", "startpage.com", "search.brave.com", "yahoo.com"}},
}

var suffixHostHintGroups = []struct {
	t     SiteType
	hosts []string
}{
	{SiteTypeEcommerceRetail, []string{"amazon.com", "amazon.in", "amazon.co.uk", "flipkart.com", "walmart.com", "target.com", "bestbuy.com", "ikea.com", "myntra.com", "shopify.com"}},
	{SiteTypeMarketplace, []string{"ebay.com", "etsy.com", "aliexpress.com", "alibaba.com", "myshopify.com"}},
	{SiteTypeClassifieds, []string{"craigslist.org", "olx.in", "olx.com", "gumtree.com", "quikr.com"}},
	{SiteTypeDealsCoupons, []string{"retailmenot.com", "slickdeals.net", "groupon.com", "couponfollow.com"}},
	{SiteTypeReviewsCompare, []string{"trustpilot.com", "yelp.com", "g2.com", "capterra.com", "tripadvisor.com", "rtings.com"}},
	{SiteTypeBooking, []string{"booking.com", "airbnb.com", "expedia.com", "makemytrip.com", "agoda.com", "kayak.com", "opentable.com"}},
	{SiteTypeEventTicketing, []string{"eventbrite.com", "ticketmaster.com", "bookmyshow.com", "stubhub.com"}},
	{SiteTypeJobBoards, []string{"indeed.com", "glassdoor.com", "naukri.com", "monster.com", "ziprecruiter.com", "linkedin.com/jobs"}},
	{SiteTypeCrowdfunding, []string{"kickstarter.com", "gofundme.com", "indiegogo.com", "patreon.com", "justgiving.com"}},
	{SiteTypeOnlineLearning, []string{"coursera.org", "udemy.com", "edx.org", "khanacademy.org", "udacity.com", "skillshare.com"}},
	{SiteTypeVideoPlatform, []string{"youtube.com", "vimeo.com", "twitch.tv", "dailymotion.com", "netflix.com", "hulu.com", "primevideo.com"}},
	{SiteTypeAudioPodcast, []string{"spotify.com", "soundcloud.com", "podcasts.apple.com", "music.apple.com", "bandcamp.com"}},
	{SiteTypePhotoGallery, []string{"flickr.com", "unsplash.com", "pexels.com", "pixabay.com", "500px.com", "shutterstock.com"}},
	{SiteTypeOnlineGames, []string{"miniclip.com", "poki.com", "crazygames.com", "kongregate.com"}},
	{SiteTypeSocialNetwork, []string{"facebook.com", "instagram.com", "twitter.com", "x.com", "linkedin.com", "tiktok.com", "pinterest.com", "threads.net", "snapchat.com", "mastodon.social"}},
	{SiteTypeQandA, []string{"stackoverflow.com", "stackexchange.com", "quora.com"}},
	{SiteTypeForums, []string{"reddit.com", "news.ycombinator.com", "xda-developers.com"}},
	{SiteTypeWiki, []string{"wikipedia.org", "wikimedia.org", "wikihow.com", "fandom.com", "wiktionary.org"}},
	{SiteTypeCodeHosting, []string{"github.com", "gitlab.com", "bitbucket.org", "codeberg.org", "sourcehut.org"}},
	{SiteTypeDocumentation, []string{"readthedocs.io", "gitbook.io", "mintlify.app", "developer.mozilla.org", "docs.rs"}},
	{SiteTypeSoftwareCatalogs, []string{"softonic.com", "filehippo.com", "apkpure.com", "sourceforge.net", "play.google.com", "apps.apple.com", "f-droid.org", "download.cnet.com"}},
	{SiteTypeFileSharing, []string{"dropbox.com", "wetransfer.com", "mega.nz", "drive.google.com", "box.com"}},
	{SiteTypeAcademicResearch, []string{"arxiv.org", "ssrn.com", "pubmed.ncbi.nlm.nih.gov", "researchgate.net", "sciencedirect.com", "springer.com", "jstor.org", "semanticscholar.org", "scholar.google.com"}},
	{SiteTypeDigitalLibrary, []string{"archive.org", "gutenberg.org", "openlibrary.org"}},
	{SiteTypeNewsletter, []string{"substack.com", "beehiiv.com", "buttondown.email"}},
	{SiteTypeBlog, []string{"medium.com", "blogspot.com", "wordpress.com", "blogger.com", "hashnode.com", "dev.to", "tumblr.com"}},
	{SiteTypeNewsEditorial, []string{"nytimes.com", "bbc.com", "bbc.co.uk", "cnn.com", "theguardian.com", "reuters.com", "washingtonpost.com", "bloomberg.com", "ndtv.com", "hindustantimes.com", "thehindu.com", "indiatimes.com"}},
	{SiteTypeDirectories, []string{"yellowpages.com", "justdial.com", "yell.com"}},
}

var subdomainHints = map[string]SiteType{
	"docs": SiteTypeDocumentation, "documentation": SiteTypeDocumentation, "wiki": SiteTypeWiki,
	"developer": SiteTypeAPIPlatform, "developers": SiteTypeAPIPlatform, "api": SiteTypeAPIPlatform,
	"help": SiteTypeHelpCenters, "support": SiteTypeHelpCenters, "kb": SiteTypeHelpCenters, "faq": SiteTypeHelpCenters,
	"blog": SiteTypeBlog, "news": SiteTypeNewsEditorial,
	"shop": SiteTypeEcommerceRetail, "store": SiteTypeEcommerceRetail,
	"forum": SiteTypeForums, "forums": SiteTypeForums, "community": SiteTypeForums,
	"careers": SiteTypeJobBoards, "jobs": SiteTypeJobBoards,
	"learn": SiteTypeOnlineLearning, "academy": SiteTypeOnlineLearning, "courses": SiteTypeOnlineLearning,
	"app": SiteTypeSaaS, "dashboard": SiteTypeSaaS,
	"login": SiteTypeCustomerPortal, "account": SiteTypeCustomerPortal, "accounts": SiteTypeCustomerPortal, "portal": SiteTypeCustomerPortal, "sso": SiteTypeCustomerPortal, "auth": SiteTypeCustomerPortal,
	"download": SiteTypeSoftwareCatalogs, "downloads": SiteTypeSoftwareCatalogs,
	"tickets": SiteTypeEventTicketing, "git": SiteTypeCodeHosting,
	"games": SiteTypeOnlineGames, "play": SiteTypeOnlineGames,
	"video": SiteTypeVideoPlatform, "watch": SiteTypeVideoPlatform, "tv": SiteTypeVideoPlatform,
	"podcast": SiteTypeAudioPodcast, "podcasts": SiteTypeAudioPodcast,
	"photos": SiteTypePhotoGallery, "gallery": SiteTypePhotoGallery, "images": SiteTypePhotoGallery,
	"deals": SiteTypeDealsCoupons, "coupons": SiteTypeDealsCoupons,
	"search": SiteTypeSearchEngine, "tools": SiteTypeOnlineTools,
	"newsletter": SiteTypeNewsletter, "research": SiteTypeAcademicResearch,
}

var (
	exactHostHints  = map[string]SiteType{}
	suffixHostHints = map[string]SiteType{}
	secondLevelTLD  = map[string]bool{"co": true, "com": true, "org": true, "net": true, "gov": true, "ac": true, "edu": true}
	priceRegex      = regexp.MustCompile(`(?i)(?:[$€£₹¥]\s?\d[\d,]*(?:\.\d{1,2})?|\b(?:usd|eur|gbp|inr)\s?\d[\d,]*(?:\.\d{1,2})?|\brs\.?\s?\d[\d,]*)`)

	parkedPhrases = normalizeTerms([]string{
		"this domain is for sale", "domain is for sale", "buy this domain", "this domain may be for sale",
		"this domain is parked", "parked domain", "parked free", "inquire about this domain",
		"domain name is for sale", "this domain has expired", "domain is available for purchase",
	})
	parkedFingerprints = []string{"sedoparking", "parkingcrew", "bodis.com", "hugedomains.com", "afternic.com", "domainnamesales"}

	comingSoonPhrases = normalizeTerms([]string{
		"coming soon", "under construction", "launching soon", "website under maintenance", "site under maintenance",
		"under maintenance", "scheduled maintenance", "be back soon", "we will be back", "we ll be back",
		"new website coming", "opening soon", "site is being updated", "website is coming soon",
	})

	errorPhrases = normalizeTerms([]string{
		"404 not found", "page not found", "error 404", "404 error", "403 forbidden", "access denied",
		"502 bad gateway", "503 service unavailable", "service temporarily unavailable", "this site can t be reached",
		"just a moment", "checking your browser", "verify you are human", "are you a robot", "attention required",
		"enable javascript and cookies to continue", "request blocked", "too many requests",
		"welcome to nginx", "apache2 default page", "apache2 ubuntu default page", "iis windows server",
	})
)

func init() {
	for _, g := range exactHostHintGroups {
		for _, h := range g.hosts {
			exactHostHints[h] = g.t
		}
	}
	for _, g := range suffixHostHintGroups {
		for _, h := range g.hosts {
			suffixHostHints[h] = g.t
		}
	}
	for i := range siteTypeRules {
		r := &siteTypeRules[i]
		r.urlTerms = normalizeTerms(r.urlTerms)
		r.titleTerms = normalizeTerms(r.titleTerms)
		r.bodyTerms = normalizeTerms(r.bodyTerms)
		r.linkTerms = normalizeTerms(r.linkTerms)
		r.negativeTerms = normalizeTerms(r.negativeTerms)
		for j := range r.schemaTypes {
			r.schemaTypes[j] = strings.ReplaceAll(strings.ToLower(r.schemaTypes[j]), " ", "")
		}
	}
}

// ---------------------------------------------------------------------------
// Public API
// ---------------------------------------------------------------------------

func (c WebsiteTypeClassifier) Classify(rawURL string, initialHTML []byte) SiteType {
	return c.ClassifyDetailed(rawURL, initialHTML).Type
}

func (WebsiteTypeClassifier) ClassifyDetailed(rawURL string, initialHTML []byte) TypeResult {
	sig := extractTypeSignals(rawURL, initialHTML)
	return classifyDetailedSignals(sig)
}

func classifyDetailedSignals(sig *typeSignals) TypeResult {
	if t, ok := detectInactiveSite(sig); ok {
		return TypeResult{Type: t, Score: 99, Confidence: 0.9}
	}

	hints := collectHostHints(sig.rawHost)

	type typeScore struct {
		idx      int
		score    int
		evidence int
	}
	scores := make([]typeScore, 0, len(siteTypeRules))
	for i := range siteTypeRules {
		score, kinds := scoreRule(&siteTypeRules[i], sig)
		if h, ok := hints[siteTypeRules[i].siteType]; ok {
			score += h
			kinds++
		}
		// A type backed only by a stray word in the body is not trusted.
		if kinds < minEvidenceKinds && score < trustedTypeScore && score >= minTypeScore {
			score = minTypeScore - 1
		}
		scores = append(scores, typeScore{i, score, kinds})
	}

	sort.SliceStable(scores, func(a, b int) bool {
		if scores[a].score != scores[b].score {
			return scores[a].score > scores[b].score
		}
		return scores[a].idx < scores[b].idx // rule order = specificity
	})

	best, second := scores[0], scores[1]
	res := TypeResult{
		Type:          SiteTypeGeneric,
		Score:         best.score,
		RunnerUp:      siteTypeRules[second.idx].siteType,
		RunnerUpScore: second.score,
	}

	if best.score < minTypeScore {
		return res
	}
	ambiguous := second.score > 0 && second.score*100 >= best.score*85
	if ambiguous && best.score < confidentTypeScore {
		return res
	}

	runner := second.score
	if runner < 0 {
		runner = 0
	}
	res.Type = siteTypeRules[best.idx].siteType
	res.Confidence = float64(best.score) / float64(best.score+runner+4)
	return res
}

// ---------------------------------------------------------------------------
// Scoring
// ---------------------------------------------------------------------------

// scoreRule returns the score and the number of distinct evidence kinds.
func scoreRule(r *siteTypeRule, s *typeSignals) (int, int) {
	score, kinds := 0, 0

	u := 0
	for _, t := range r.urlTerms {
		if urlHit(s, t) {
			u += wURL
		}
	}
	u = capInt(u, 12)

	ti := 0
	for _, t := range r.titleTerms {
		if termCount(s.titleWords, t, 1) > 0 {
			ti += wTitle
		}
	}
	ti = capInt(ti, maxTitleScore)

	bo := 0
	for _, t := range r.bodyTerms {
		bo += wBody * termCount(s.bodyWords, t, 2)
	}
	bo = capInt(bo, maxBodyScore)

	li := 0
	for _, t := range r.linkTerms {
		if termCount(s.linkWords, t, 1) > 0 {
			li += wLink
		}
	}
	li = capInt(li, maxLinkScore)

	sc := 0
	for _, st := range r.schemaTypes {
		if _, ok := s.schemaTypes[st]; ok {
			sc += wSchema
		}
	}
	sc = capInt(sc, 16)

	og := 0
	for _, o := range r.ogTypes {
		if s.ogType == o {
			og = wOG
			break
		}
	}

	pl := 0
	for _, p := range r.platforms {
		if strings.Contains(s.platformText, p) {
			pl += wPlatform
		}
	}
	pl = capInt(pl, 16)

	bst := 0
	if r.boost != nil {
		bst = r.boost(s)
	}

	neg := 0
	for _, t := range r.negativeTerms {
		if termCount(s.titleWords, t, 1) > 0 || termCount(s.bodyWords, t, 1) > 0 || termCount(s.linkWords, t, 1) > 0 {
			neg += wNegative
		}
	}
	neg = capInt(neg, maxNegativeScore)

	score = u + ti + bo + li + sc + og + pl + bst - neg

	for _, v := range []int{u, ti, li, sc, og, pl, bst} {
		if v > 0 {
			kinds++
		}
	}
	if bo >= 4 {
		kinds++
	}
	return score, kinds
}

func urlHit(s *typeSignals, term string) bool {
	if term == "" {
		return false
	}
	if strings.Contains(s.urlWords, " "+term+" ") {
		return true
	}
	// Concatenated domains such as "dogtrainingmarketplace.com".
	compact := strings.ReplaceAll(term, " ", "")
	return len(compact) >= 7 && strings.Contains(s.rawHost, compact)
}

func linkHas(s *typeSignals, terms ...string) bool {
	for _, t := range terms {
		if termCount(s.linkWords, normalizeClassifierText(t), 1) > 0 {
			return true
		}
	}
	return false
}

// termCount counts whole-word occurrences of a normalized term (plus simple plural).
func termCount(padded, term string, limit int) int {
	if term == "" {
		return 0
	}
	n := strings.Count(padded, " "+term+" ") + strings.Count(padded, " "+term+"s ")
	if n > limit {
		return limit
	}
	return n
}

func capInt(v, limit int) int {
	if v > limit {
		return limit
	}
	return v
}

func normalizeTerms(terms []string) []string {
	out := make([]string, 0, len(terms))
	for _, t := range terms {
		if n := normalizeClassifierText(t); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func typePad(s string) string {
	return " " + normalizeClassifierText(s) + " "
}

// ---------------------------------------------------------------------------
// Host hints
// ---------------------------------------------------------------------------

func collectHostHints(host string) map[SiteType]int {
	out := map[SiteType]int{}
	h := strings.TrimPrefix(host, "www.")
	if h == "" {
		return out
	}
	if t, ok := exactHostHints[h]; ok {
		out[t] += wHostHint
	}
	labels := strings.Split(h, ".")
	for i := 0; i < len(labels)-1; i++ {
		if t, ok := suffixHostHints[strings.Join(labels[i:], ".")]; ok {
			out[t] += wHostHint
			break
		}
	}
	if len(labels) >= 3 && !(len(labels) == 3 && secondLevelTLD[labels[1]]) {
		if t, ok := subdomainHints[labels[0]]; ok {
			out[t] += wSubdomainHint
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Parked / coming soon / error pages
// ---------------------------------------------------------------------------

func detectInactiveSite(s *typeSignals) (SiteType, bool) {
	if s.wordCount < 400 {
		for _, p := range parkedPhrases {
			if termCount(s.fullWords, p, 1) > 0 || termCount(s.titleWords, p, 1) > 0 {
				return SiteTypeParkedDomain, true
			}
		}
		for _, f := range parkedFingerprints {
			if strings.Contains(s.platformText, f) {
				return SiteTypeParkedDomain, true
			}
		}
	}
	if s.wordCount < 250 {
		for _, p := range errorPhrases {
			if termCount(s.fullWords, p, 1) > 0 || termCount(s.titleWords, p, 1) > 0 {
				return SiteTypeErrorPage, true
			}
		}
		for _, p := range comingSoonPhrases {
			if termCount(s.fullWords, p, 1) > 0 || termCount(s.titleWords, p, 1) > 0 {
				return SiteTypeComingSoon, true
			}
		}
	}
	return "", false
}

// ---------------------------------------------------------------------------
// Signal extraction
// ---------------------------------------------------------------------------

func extractTypeSignals(rawURL string, html []byte) *typeSignals {
	sig := &typeSignals{schemaTypes: map[string]struct{}{}}

	host, path := "", ""
	if u, err := url.Parse(rawURL); err == nil && u != nil {
		host = strings.ToLower(u.Hostname())
		path = strings.ToLower(u.Path)
	}
	sig.rawHost, sig.rawPath = host, path
	sig.urlWords = typePad(host + " " + path)

	lower := strings.ToLower(string(html))
	if len(lower) > maxFingerprintBytes {
		lower = lower[:maxFingerprintBytes]
	}

	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(html))
	if err != nil {
		text := string(html)
		if len(text) > maxTextChars {
			text = text[:maxTextChars]
		}
		sig.bodyWords = typePad(text)
		sig.fullWords = sig.bodyWords
		sig.platformText = lower
		sig.wordCount = len(strings.Fields(text))
		return sig
	}

	attr := func(sel string) string { return doc.Find(sel).First().AttrOr("content", "") }
	generator := attr(`meta[name="generator"]`)
	sig.ogType = strings.ToLower(strings.TrimSpace(attr(`meta[property="og:type"]`)))
	sig.platformText = strings.ToLower(generator) + " " + lower

	headings := make([]string, 0, 12)
	doc.Find("h1, h2, h3").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		headings = append(headings, s.Text())
		return len(headings) < 12
	})
	sig.titleWords = typePad(strings.Join([]string{
		doc.Find("title").First().Text(),
		attr(`meta[name="description"]`),
		attr(`meta[property="og:title"]`),
		attr(`meta[property="og:description"]`),
		attr(`meta[property="og:site_name"]`),
		attr(`meta[name="keywords"]`),
		strings.Join(headings, " "),
	}, " "))

	sig.hasFeed = doc.Find(`link[type="application/rss+xml"], link[type="application/atom+xml"]`).Length() > 0
	collectDocumentSchemaTypes(doc, sig.schemaTypes)

	// Structural counts (before any element is removed).
	sig.articles = doc.Find("article").Length()
	sig.times = doc.Find(`time, [itemprop="datePublished"]`).Length()
	sig.videos = doc.Find("video").Length() +
		doc.Find(`iframe[src*="youtube"], iframe[src*="vimeo"], iframe[src*="dailymotion"], iframe[src*="twitch"]`).Length()
	sig.audios = doc.Find("audio").Length()
	sig.forms = doc.Find("form").Length()
	sig.fieldInputs = doc.Find(`input:not([type="hidden"]):not([type="submit"]):not([type="button"]), select, textarea`).Length()
	sig.searchInputs = doc.Find(`input[type="search"], input[name="q"], input[name="s"], input[name="query"], form[role="search"]`).Length()
	sig.passwordInputs = doc.Find(`input[type="password"]`).Length()
	sig.fileInputs = doc.Find(`input[type="file"]`).Length()
	sig.canvases = doc.Find("canvas").Length()
	sig.codeBlocks = doc.Find("pre").Length()
	sig.images = doc.Find("img").Length()

	// Links and buttons: internal paths + visible text.
	linkParts := make([]string, 0, 300)
	doc.Find("a[href]").EachWithBreak(func(i int, a *goquery.Selection) bool {
		href := strings.TrimSpace(a.AttrOr("href", ""))
		lh := strings.ToLower(href)
		if href == "" || strings.HasPrefix(lh, "#") || strings.HasPrefix(lh, "javascript:") ||
			strings.HasPrefix(lh, "mailto:") || strings.HasPrefix(lh, "tel:") {
			return true
		}
		internal, p := true, href
		if u, err := url.Parse(href); err == nil {
			if u.Host != "" && !sameSite(u.Hostname(), host) {
				internal = false
			}
			p = u.Path
		}
		text := a.Text()
		if len(text) > 80 {
			text = text[:80]
		}
		if internal {
			sig.internalLinks++
			linkParts = append(linkParts, p)
		}
		linkParts = append(linkParts, text)
		return i < 600
	})
	doc.Find(`button, input[type="submit"], input[type="button"], [role="button"], .btn, .button`).EachWithBreak(func(i int, b *goquery.Selection) bool {
		t := b.Text()
		if strings.TrimSpace(t) == "" {
			t = b.AttrOr("value", "")
		}
		if len(t) > 60 {
			t = t[:60]
		}
		linkParts = append(linkParts, t)
		return i < 100
	})
	sig.linkWords = typePad(strings.Join(linkParts, " "))

	// Body text.
	doc.Find("script, style, noscript, svg, template, iframe").Remove()
	fullRaw := truncateText(doc.Find("body").Text(), maxTextChars)
	sig.fullWords = typePad(fullRaw)
	sig.wordCount = len(strings.Fields(fullRaw))

	doc.Find(`nav, header, footer, aside, [role="navigation"], [role="banner"], [role="contentinfo"], #cookie-banner, .cookie-banner, #cookie-notice, .cookie-notice, .cookie-consent, #onetrust-consent-sdk, #CybotCookiebotDialog`).Remove()
	mainRaw := ""
	if m := doc.Find(`main, [role="main"], #main, #content`).First(); m.Length() > 0 {
		mainRaw = m.Text()
	} else {
		mainRaw = doc.Find("body").Text()
	}
	mainRaw = truncateText(mainRaw, maxTextChars)
	if len(strings.TrimSpace(mainRaw)) < 300 {
		mainRaw = fullRaw
	}
	sig.bodyWords = typePad(mainRaw)
	sig.priceCount = len(priceRegex.FindAllStringIndex(mainRaw, 40))

	return sig
}

func truncateText(s string, limit int) string {
	if len(s) > limit {
		return s[:limit]
	}
	return s
}

// ---------------------------------------------------------------------------
// Shared helpers (also used by the topic classifier)
// ---------------------------------------------------------------------------

func classifierSignals(initialHTML []byte) (string, string, map[string]struct{}) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(initialHTML))
	if err != nil {
		return "", normalizeClassifierText(string(initialHTML)), nil
	}

	metaText := strings.Join([]string{
		doc.Find("title").First().Text(),
		doc.Find(`meta[name="description"]`).First().AttrOr("content", ""),
		doc.Find(`meta[property="og:title"]`).First().AttrOr("content", ""),
		doc.Find(`meta[property="og:description"]`).First().AttrOr("content", ""),
		doc.Find("h1, h2").First().Text(),
	}, " ")

	schemaTypes := make(map[string]struct{})
	collectDocumentSchemaTypes(doc, schemaTypes)

	doc.Find("script, style, noscript, svg, template").Remove()
	bodyText := doc.Find("body").Text()

	return normalizeClassifierText(metaText), normalizeClassifierText(bodyText), schemaTypes
}

// collectDocumentSchemaTypes reads microdata, RDFa and JSON-LD types.
func collectDocumentSchemaTypes(doc *goquery.Document, types map[string]struct{}) {
	doc.Find(`[itemtype]`).Each(func(_ int, s *goquery.Selection) {
		for _, item := range strings.Fields(s.AttrOr("itemtype", "")) {
			addSchemaType(types, item)
		}
	})
	doc.Find(`[typeof]`).Each(func(_ int, s *goquery.Selection) {
		for _, item := range strings.Fields(s.AttrOr("typeof", "")) {
			addSchemaType(types, item)
		}
	})
	doc.Find(`script[type="application/ld+json"]`).Each(func(_ int, s *goquery.Selection) {
		var value any
		if json.NewDecoder(strings.NewReader(s.Text())).Decode(&value) == nil {
			collectSchemaTypes(value, types)
		}
	})
}

func addSchemaType(types map[string]struct{}, raw string) {
	if len(types) >= maxSignalItems {
		return
	}
	if key := schemaKey(raw); key != "" {
		types[key] = struct{}{}
	}
}

// schemaKey turns "https://schema.org/NewsArticle" or "schema:Product" into a normalized key.
func schemaKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.LastIndexAny(raw, "/#:"); i >= 0 {
		raw = raw[i+1:]
	}
	return normalizeClassifierText(raw)
}

func collectSchemaTypes(value any, types map[string]struct{}) {
	if len(types) >= maxSignalItems {
		return
	}
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if len(types) >= maxSignalItems {
				break
			}
			if key == "@type" {
				switch schemaType := child.(type) {
				case string:
					addSchemaType(types, schemaType)
				case []any:
					for _, item := range schemaType {
						if name, ok := item.(string); ok {
							addSchemaType(types, name)
						}
					}
				}
				continue
			}
			collectSchemaTypes(child, types)
		}
	case []any:
		for _, child := range value {
			if len(types) >= maxSignalItems {
				break
			}
			collectSchemaTypes(child, types)
		}
	}
}

func scoreTerms(text string, terms []string, weight int) int {
	score := 0
	for _, term := range terms {
		normalizedTerm := normalizeClassifierText(term)
		if normalizedTerm != "" && strings.Contains(" "+text+" ", " "+normalizedTerm+" ") {
			score += weight
		}
	}
	return score
}

func normalizeClassifierText(value string) string {
	var normalized strings.Builder
	space := true
	for _, char := range strings.ToLower(value) {
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			normalized.WriteRune(char)
			space = false
		} else if !space {
			normalized.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(normalized.String())
}
