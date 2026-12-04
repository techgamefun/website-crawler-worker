package crawler

// Drop-in replacement for your existing classifier file (same package, same
// public API: WebsiteTopicClassifier.Classify). It still calls your existing
// helper classifierSignals(initialHTML) -> (metaText, bodyText, _).
//
// NOTE: written without a Go toolchain, so run `go vet ./... && go build ./...`
// before shipping.

import (
	"math"
	"net/url"
	"sort"
	"strings"
)

const (
	maxWebsiteTopics    = 5
	minTopicScore       = 6.0
	urlOnlyMinScore     = 3.0 // used only when the page gave no meta/body text at all (fetch failed / empty)
	relativeTopicCutoff = 0.5 // topic must reach 50% of the best topic's score
	maxCountPerTerm     = 3   // a term repeated 50 times is not 50x stronger
	maxBodyWords        = 30000
	maxPhraseWords      = 5    // longest phrase incl. "this domain is for sale"
	bodyScoreCap        = 30.0 // long pages must not win just by being long
	bodyHeadWords       = 400  // lead of the page counts extra (hero / headline area)
	headBoost           = 0.5
	agreementBonus      = 1.15 // URL/meta AND body agree -> more reliable

	urlHostScore     = 4.0
	urlPathScore     = 2.0
	urlPhraseScore   = 3.0
	metaPhraseScore  = 4.0
	metaKeywordScore = 3.0
	bodyPhraseScore  = 2.0
	bodyKeywordScore = 1.0

	compoundLongFactor   = 0.75 // "machinelearning" contains "learning" (len >= 5)
	compoundShortFactor  = 0.5  // "techcrunch" starts with "tech" (len == 4, prefix only)
	unsegmentablePenalty = 0.6  // long substring hit whose leftover text is not made of known words
)

// websiteTopicRule describes a SUBJECT a website can be about (not a business model).
// Conventions: list SINGULAR forms (plurals are matched automatically); phrases
// must be <= 5 words; keep keywords specific (generic words like "menu",
// "policy", "analytics" appear in every site's nav/footer and cause false hits).
type websiteTopicRule struct {
	topic    string
	urlTerms []string // matched against hostname + path
	phrases  []string // multi-word, high confidence
	keywords []string // single words, low confidence
}

type WebsiteTopicClassifier struct{}

var websiteTopicRules = []websiteTopicRule{
	// ---- Technology ----
	{topic: "technology", urlTerms: []string{"tech", "gadget", "techno", "technology"}, phrases: []string{"tech news", "latest technology", "tech review", "emerging technology", "tech industry", "tech gadget"}, keywords: []string{"gadget", "hardware", "tech", "gizmo"}},
	{topic: "smartphones", urlTerms: []string{"phone", "mobile", "smartphone", "handset"}, phrases: []string{"phone review", "best smartphone", "mobile phone", "phone spec", "camera phone", "flagship phone", "phone launch", "smartphone comparison"}, keywords: []string{"smartphone", "handset", "5g", "chipset", "snapdragon", "amoled", "mediatek", "exynos"}},
	{topic: "android", urlTerms: []string{"android", "apk"}, phrases: []string{"android phone", "android app", "android update", "android os", "custom rom", "android tablet", "google pixel"}, keywords: []string{"android", "samsung", "xiaomi", "oneplus", "apk", "oppo", "motorola", "lineageos"}},
	{topic: "apple and ios", urlTerms: []string{"apple", "iphone", "ios", "macos", "ipad", "macbook", "airpod"}, phrases: []string{"ios update", "apple watch", "macbook pro", "iphone review", "apple event", "apple vision pro"}, keywords: []string{"iphone", "ipad", "macbook", "airpod", "ios", "macos", "imac", "watchos", "siri"}},
	{topic: "software development", urlTerms: []string{"developer", "code", "coding", "programming", "github", "dev", "devops", "opensource", "software"}, phrases: []string{"open source", "source code", "software development", "web development", "developer documentation", "pull request", "code review", "api reference", "stack overflow", "unit test", "command line", "software engineer", "software engineering", "rest api", "version control"}, keywords: []string{"programming", "javascript", "python", "golang", "api", "framework", "compiler", "backend", "frontend", "devops", "github", "repository", "typescript", "kubernetes", "docker", "debugging", "sdk", "algorithm"}},
	{topic: "artificial intelligence", urlTerms: []string{"ai", "ml", "machinelearning", "llm", "gpt", "openai", "chatgpt", "deeplearning", "artificialintelligence"}, phrases: []string{"artificial intelligence", "machine learning", "deep learning", "large language model", "neural network", "generative ai", "computer vision", "ai model", "ai tool", "prompt engineering", "natural language processing", "ai agent", "ai assistant", "training data"}, keywords: []string{"chatbot", "llm", "gpt", "tensorflow", "pytorch", "openai", "chatgpt", "nlp", "mlops"}},
	{topic: "cybersecurity", urlTerms: []string{"cyber", "cybersecurity", "infosec", "pentest", "appsec"}, phrases: []string{"cyber security", "threat intelligence", "data breach", "penetration testing", "endpoint protection", "vulnerability assessment", "zero day", "security vulnerability", "phishing attack", "network security", "information security", "ransomware attack", "security operation"}, keywords: []string{"malware", "ransomware", "phishing", "firewall", "encryption", "exploit", "cve", "siem", "ddos", "hacker", "vulnerability", "botnet"}},
	{topic: "gaming", urlTerms: []string{"game", "gaming", "esport", "playstation", "xbox", "steampowered", "steamcommunity", "gamer"}, phrases: []string{"video game", "game review", "game walkthrough", "pc gaming", "console game", "game guide", "game release", "gaming news", "best game"}, keywords: []string{"gamer", "gameplay", "multiplayer", "fps", "rpg", "minecraft", "fortnite", "nintendo", "roblox", "valorant", "esport", "mmorpg", "dlc", "speedrun"}},
	{topic: "consumer electronics", urlTerms: []string{"electronic", "laptop", "headphone", "smartwatch"}, phrases: []string{"laptop review", "smart tv", "wireless earbud", "smart home device", "best laptop", "noise cancelling", "gaming laptop", "home theater", "smart speaker"}, keywords: []string{"laptop", "headphone", "television", "smartwatch", "tablet", "earbud", "soundbar", "gpu", "ssd"}},
	{topic: "web hosting and domains", urlTerms: []string{"hosting", "vps", "webhosting", "cpanel"}, phrases: []string{"web hosting", "domain name", "shared hosting", "vps hosting", "cloud hosting", "wordpress hosting", "domain registration", "domain registrar", "dedicated server", "website builder", "ssl certificate"}, keywords: []string{"hosting", "bandwidth", "uptime", "cpanel", "nameserver"}},
	{topic: "telecom and internet", urlTerms: []string{"telecom", "broadband", "isp", "wifi", "fiber", "telco"}, phrases: []string{"internet provider", "broadband plan", "mobile network", "fiber internet", "data plan", "prepaid plan", "internet speed", "cell tower", "5g network"}, keywords: []string{"broadband", "telecom", "carrier", "wifi", "router", "bandwidth", "modem", "fibre", "prepaid", "roaming", "lte"}},
	{topic: "cryptocurrency", urlTerms: []string{"crypto", "bitcoin", "blockchain", "web3", "nft", "defi", "ethereum", "altcoin", "cryptocurrency"}, phrases: []string{"decentralized finance", "smart contract", "crypto wallet", "blockchain technology", "crypto exchange", "bitcoin price", "crypto trading", "bitcoin mining", "cryptocurrency market", "crypto news"}, keywords: []string{"bitcoin", "ethereum", "staking", "altcoin", "nft", "crypto", "blockchain", "cryptocurrency", "stablecoin", "defi", "solana", "binance", "hodl"}},
	{topic: "social media", urlTerms: []string{"socialmedia", "influencer", "instagram", "tiktok", "youtube", "facebook", "twitter", "linkedin"}, phrases: []string{"social media", "content creator", "social media marketing", "go viral", "follower growth", "social media strategy", "instagram reel", "tiktok video", "youtube channel", "social media platform", "social network"}, keywords: []string{"influencer", "hashtag", "reel", "viral", "livestream", "streamer", "vlogger"}},

	// ---- Animals & nature ----
	{topic: "pets", urlTerms: []string{"pet", "dog", "cat", "puppy", "kitten", "vet", "petcare", "veterinary", "vetclinic", "animalhospital", "petshop", "doggy"}, phrases: []string{"pet care", "dog training", "pet food", "cat food", "pet adoption", "dog breed", "veterinary clinic", "pet supply", "animal hospital", "pet vaccination", "emergency vet", "dog food", "pet insurance", "pet grooming", "dog walking", "pet store", "cat litter"}, keywords: []string{"dog", "cat", "puppy", "kitten", "pet", "vet", "leash", "aquarium", "hamster", "parrot", "veterinarian", "spay", "neuter", "kibble", "groomer", "paw"}},
	{topic: "wildlife and animals", urlTerms: []string{"wildlife", "animal", "zoo", "endangered"}, phrases: []string{"wild animal", "endangered species", "animal fact", "wildlife conservation", "bird watching", "national park", "wildlife sanctuary", "wildlife photography", "safari tour", "nature reserve"}, keywords: []string{"wildlife", "species", "habitat", "predator", "mammal", "reptile", "elephant", "tiger", "bird", "ornithology", "fauna", "amphibian", "lion", "whale", "endangered"}},
	{topic: "environment and climate", urlTerms: []string{"environment", "climate", "eco", "sustainability", "conservation", "environmental"}, phrases: []string{"climate change", "global warming", "carbon footprint", "carbon emission", "environmental protection", "zero waste", "biodiversity loss", "greenhouse gas", "sustainable living", "environmental impact", "sea level rise"}, keywords: []string{"climate", "emission", "pollution", "recycling", "ecosystem", "deforestation", "biodiversity", "carbon", "wetland", "landfill"}},
	{topic: "agriculture and farming", urlTerms: []string{"agri", "agriculture", "farm", "farming", "crop", "livestock", "agro", "agronomy", "farmer"}, phrases: []string{"crop production", "organic farming", "farm equipment", "livestock management", "precision agriculture", "soil health", "crop yield", "farm machinery", "dairy farming", "poultry farming"}, keywords: []string{"farmer", "harvest", "irrigation", "fertilizer", "tractor", "crop", "livestock", "pesticide", "poultry", "dairy", "horticulture", "agronomist"}},
	{topic: "outdoors and camping", urlTerms: []string{"outdoor", "camping", "hiking", "fishing", "hunting", "trekking", "climbing", "kayaking", "mountaineering"}, phrases: []string{"camping gear", "hiking trail", "fishing tip", "outdoor adventure", "backpacking guide", "camping site", "rock climbing", "hunting season", "fishing rod", "hiking boot"}, keywords: []string{"camping", "hiking", "trekking", "tent", "trail", "fishing", "kayak", "campsite", "backpack", "bushcraft", "angler", "canoe"}},

	// ---- Food ----
	{topic: "food and recipes", urlTerms: []string{"recipe", "cooking", "kitchen", "baking", "foodie", "cookbook", "foodblog"}, phrases: []string{"easy recipe", "step by step recipe", "cooking tip", "meal prep", "healthy recipe", "baking tip", "recipe idea", "quick dinner", "one pot", "air fryer", "slow cooker", "comfort food", "home cooking", "cook time", "prep time"}, keywords: []string{"recipe", "ingredient", "cook", "bake", "dessert", "vegan", "tablespoon", "teaspoon", "preheat", "simmer", "skillet", "marinade", "dough", "cooking", "baking", "casserole", "vegetarian", "oven"}},
	{topic: "restaurants and dining", urlTerms: []string{"restaurant", "cafe", "dining", "bistro", "catering", "pizzeria", "eatery", "bakery", "steakhouse", "pizza"}, phrases: []string{"restaurant menu", "table reservation", "fine dining", "catering service", "happy hour", "book a table", "dine in", "our menu", "reserve a table", "delivery and takeout"}, keywords: []string{"chef", "cuisine", "takeout", "brunch", "waiter", "sommelier", "appetizer", "entree", "bartender", "gastropub", "dine"}},
	{topic: "beverages", urlTerms: []string{"coffee", "tea", "wine", "beer", "brewery", "whisky", "whiskey", "juice", "cocktail", "winery", "distillery", "vodka"}, phrases: []string{"craft beer", "wine tasting", "coffee bean", "specialty coffee", "tea blend", "cocktail recipe", "wine list", "single malt", "loose leaf tea", "cold brew", "wine region"}, keywords: []string{"coffee", "espresso", "wine", "beer", "tea", "cocktail", "vineyard", "brewing", "whisky", "whiskey", "barista", "latte", "sommelier", "bourbon", "brewery"}},

	// ---- Health & body ----
	{topic: "health and medicine", urlTerms: []string{"health", "medical", "clinic", "hospital", "doctor", "pharmacy", "healthcare", "medicine", "nurse", "physician"}, phrases: []string{"patient care", "medical service", "healthcare provider", "clinical trial", "primary care", "medical condition", "side effect", "health condition", "medical advice", "medical center", "emergency room"}, keywords: []string{"doctor", "physician", "symptom", "treatment", "disease", "diagnosis", "medication", "surgery", "patient", "clinical", "nurse", "prescription", "pharmacist", "hospital", "medicine", "dosage"}},
	{topic: "fitness and exercise", urlTerms: []string{"fitness", "gym", "workout", "yoga", "bodybuilding", "crossfit", "pilates"}, phrases: []string{"weight loss", "workout routine", "strength training", "personal trainer", "muscle building", "home workout", "fat loss", "gym membership", "cardio workout", "yoga class", "workout plan", "muscle gain"}, keywords: []string{"workout", "gym", "cardio", "protein", "yoga", "exercise", "fitness", "pilates", "hiit", "deadlift", "squat", "dumbbell", "kettlebell", "treadmill", "bodybuilding"}},
	{topic: "mental health", urlTerms: []string{"mentalhealth", "therapy", "counseling", "mindfulness", "psychology", "therapist", "psychiatry", "wellbeing"}, phrases: []string{"mental health", "anxiety disorder", "stress management", "cognitive behavioral therapy", "emotional wellbeing", "self care", "panic attack", "mental wellness", "talk therapy", "mental illness", "burnout recovery"}, keywords: []string{"anxiety", "depression", "therapist", "mindfulness", "meditation", "psychologist", "counseling", "psychiatrist", "trauma", "ptsd", "adhd", "bipolar", "cbt"}},
	{topic: "beauty and skincare", urlTerms: []string{"beauty", "skincare", "makeup", "cosmetic", "salon", "hair", "haircare", "hairstyle", "barber", "spa"}, phrases: []string{"skin care", "makeup tutorial", "hair care", "anti aging", "beauty product", "beauty salon", "beauty tip", "hair color", "nail art", "skin type", "hair removal", "facial treatment"}, keywords: []string{"skincare", "makeup", "serum", "moisturizer", "lipstick", "haircare", "cosmetic", "mascara", "eyeshadow", "manicure", "concealer", "sunscreen", "shampoo"}},
	{topic: "dental care", urlTerms: []string{"dental", "dentist", "orthodontic", "dentistry", "orthodontist"}, phrases: []string{"dental care", "teeth whitening", "dental implant", "root canal", "family dentistry", "dental clinic", "dental checkup", "gum disease", "cosmetic dentistry", "dental crown", "wisdom teeth", "tooth extraction"}, keywords: []string{"dentist", "teeth", "tooth", "orthodontist", "cavity", "invisalign", "enamel", "gum", "dentistry"}},
	{topic: "nutrition and diet", urlTerms: []string{"nutrition", "diet", "vitamin", "supplement", "keto", "dietitian", "nutritionist"}, phrases: []string{"healthy diet", "nutrition fact", "weight management", "dietary supplement", "intermittent fasting", "balanced diet", "meal plan", "calorie intake", "low carb", "macronutrient", "gut health"}, keywords: []string{"nutrition", "calorie", "vitamin", "supplement", "keto", "protein", "dietitian", "nutrient", "carb", "nutritionist", "macros", "probiotic", "antioxidant"}},
	{topic: "parenting and family", urlTerms: []string{"parenting", "baby", "kid", "toddler", "pregnancy", "mommy", "newborn"}, phrases: []string{"baby care", "parenting tip", "child development", "pregnancy guide", "toddler activity", "newborn care", "baby name", "baby sleep", "potty training", "baby food", "kids activity", "raising kids"}, keywords: []string{"baby", "toddler", "newborn", "pregnancy", "parenting", "breastfeeding", "diaper", "stroller", "infant", "nursery", "preschooler", "trimester", "lullaby"}},

	// ---- Lifestyle ----
	{topic: "fashion and apparel", urlTerms: []string{"fashion", "apparel", "clothing", "jewelry", "jewellery", "boutique", "shoe", "streetwear", "lingerie", "handbag", "sneaker", "couture"}, phrases: []string{"fashion trend", "women's clothing", "men's fashion", "street style", "fashion week", "jewelry collection", "fashion brand", "fashion designer", "outfit idea", "summer collection", "size guide"}, keywords: []string{"fashion", "outfit", "dress", "sneaker", "handbag", "jewelry", "jewellery", "denim", "couture", "apparel", "wardrobe", "streetwear", "lookbook", "stylist"}},
	{topic: "travel and tourism", urlTerms: []string{"travel", "hotel", "flight", "tourism", "vacation", "trip", "holiday", "tourist", "resort", "hostel", "cruise", "getaway"}, phrases: []string{"book your stay", "travel destination", "flight booking", "hotel reservation", "holiday package", "travel guide", "things to do", "travel tip", "visa requirement", "tourist attraction", "cheap flight", "all inclusive", "travel agency", "tour package", "hotel booking", "city break", "road trip"}, keywords: []string{"itinerary", "resort", "tourist", "destination", "sightseeing", "hostel", "traveler", "traveller", "luggage", "cruise", "getaway", "tourism", "landmark", "hotel"}},
	{topic: "home and garden", urlTerms: []string{"garden", "interior", "furniture", "decor", "gardening", "plant", "homedecor", "homeimprovement", "landscaping", "houseplant"}, phrases: []string{"home decor", "interior design", "garden tip", "home improvement", "living room", "indoor plant", "landscape design", "kitchen remodel", "garden design", "bedroom decor", "backyard"}, keywords: []string{"furniture", "decor", "gardening", "landscaping", "sofa", "kitchen", "houseplant", "lawn", "patio", "mattress", "curtain", "rug", "planter", "mulch", "compost"}},
	{topic: "diy and crafts", urlTerms: []string{"diy", "craft", "handmade", "woodworking", "knitting", "sewing", "crochet", "quilting"}, phrases: []string{"do it yourself", "craft idea", "handmade gift", "woodworking project", "sewing pattern", "knitting pattern", "diy project", "craft supply", "paper craft", "crochet pattern"}, keywords: []string{"diy", "crochet", "knitting", "sewing", "woodworking", "handmade", "scrapbook", "quilting", "embroidery", "yarn", "origami", "macrame"}},
	{topic: "weddings and events", urlTerms: []string{"wedding", "bridal", "eventplanner", "bride", "groom"}, phrases: []string{"wedding planner", "wedding venue", "event planning", "bridal gown", "birthday party", "wedding photography", "wedding invitation", "wedding dress", "wedding decor", "wedding cake", "wedding photographer", "bridal shower", "party planning", "event management"}, keywords: []string{"wedding", "bride", "groom", "venue", "bridal", "bridesmaid", "honeymoon", "caterer", "banquet", "officiant"}},
	{topic: "religion and spirituality", urlTerms: []string{"church", "temple", "mosque", "faith", "spiritual", "bible", "islam", "christian", "gospel", "quran", "hindu", "jesus"}, phrases: []string{"holy bible", "daily devotional", "prayer time", "spiritual growth", "sunday service", "religious study", "bible study", "church service", "islamic teaching", "hindu temple", "word of god", "jesus christ", "holy spirit"}, keywords: []string{"prayer", "faith", "scripture", "worship", "church", "sermon", "gospel", "spiritual", "bible", "jesus", "christ", "allah", "quran", "pastor", "mosque", "temple", "hindu", "buddhist", "synagogue", "devotional", "muslim", "christian", "salvation"}},
	{topic: "astrology and horoscope", urlTerms: []string{"astrology", "horoscope", "zodiac", "tarot", "numerology", "astro", "kundli"}, phrases: []string{"daily horoscope", "zodiac sign", "birth chart", "tarot reading", "love compatibility", "astrology prediction", "natal chart", "vedic astrology", "rising sign", "mercury retrograde"}, keywords: []string{"horoscope", "zodiac", "astrology", "tarot", "numerology", "astrologer", "kundli", "retrograde", "panchang", "rashi"}},

	// ---- Entertainment & culture ----
	{topic: "sports", urlTerms: []string{"sport", "football", "soccer", "cricket", "nba", "tennis", "basketball", "baseball", "hockey", "rugby", "golf", "fifa", "nfl", "mlb", "nhl", "ipl", "wrestling", "boxing", "ufc", "olympics"}, phrases: []string{"live score", "match highlight", "sports news", "league table", "transfer news", "world cup", "match preview", "premier league", "champions league", "fantasy football", "player stats", "match report"}, keywords: []string{"football", "cricket", "soccer", "tennis", "basketball", "tournament", "championship", "athlete", "goalkeeper", "quarterback", "wicket", "innings", "scoreboard", "fixture", "playoff", "striker", "referee", "stadium"}},
	{topic: "music", urlTerms: []string{"music", "song", "lyric", "guitar", "piano", "album", "musician", "singer"}, phrases: []string{"new album", "music video", "guitar lesson", "live concert", "music production", "sheet music", "music festival", "music streaming", "music review", "record label", "music theory", "song lyric", "top songs"}, keywords: []string{"song", "album", "guitar", "piano", "singer", "concert", "playlist", "musician", "lyric", "drummer", "vocalist", "remix", "vinyl", "dj", "chord", "melody"}},
	{topic: "movies and tv", urlTerms: []string{"movie", "film", "cinema", "tv", "netflix", "anime", "bollywood", "hollywood", "imdb"}, phrases: []string{"movie review", "box office", "tv series", "official trailer", "streaming now", "cast and crew", "tv show", "film festival", "movie trailer", "watch online", "web series", "movie release", "tv guide"}, keywords: []string{"movie", "film", "actor", "trailer", "episode", "anime", "cinema", "actress", "sitcom", "screenplay", "bollywood", "hollywood", "imdb", "sequel", "filmmaker"}},
	{topic: "books and literature", urlTerms: []string{"books", "bookstore", "novel", "poetry", "ebook", "bookclub", "bookreview", "literature", "publisher"}, phrases: []string{"book review", "best seller", "book club", "short story", "reading list", "book recommendation", "bestselling author", "book series", "literary fiction", "audio book"}, keywords: []string{"novel", "author", "paperback", "fiction", "poetry", "publisher", "ebook", "hardcover", "bestseller", "literary", "memoir", "poem"}},
	{topic: "art and design", urlTerms: []string{"art", "design", "gallery", "illustration", "graphic", "artist"}, phrases: []string{"graphic design", "art gallery", "digital art", "ui design", "contemporary art", "design portfolio", "fine art", "art exhibition", "art print", "ux design", "logo design", "art museum", "design studio", "brand identity"}, keywords: []string{"artist", "painting", "sculpture", "illustration", "typography", "exhibition", "artwork", "sketch", "figma", "watercolor"}},
	{topic: "photography", urlTerms: []string{"photography", "photographer", "photo", "lens"}, phrases: []string{"photography tip", "wedding photographer", "portrait photography", "camera lens", "photo editing", "photo gallery", "product photography", "photo shoot", "photography course", "street photography", "landscape photography", "photo studio"}, keywords: []string{"photographer", "lens", "dslr", "mirrorless", "lightroom", "portrait", "aperture", "photoshoot", "shutter", "bokeh", "camera"}},
	{topic: "news and media", urlTerms: []string{"news", "times", "herald", "gazette", "tribune", "chronicle", "newspaper"}, phrases: []string{"breaking news", "latest news", "top stories", "press release", "opinion piece", "editorial board", "news report", "news update", "live updates", "news coverage", "world news", "local news", "business news"}, keywords: []string{"reporter", "headline", "journalist", "editorial", "newsroom", "correspondent", "newspaper", "broadcaster"}},
	{topic: "politics and government", urlTerms: []string{"gov", "politics", "election", "parliament", "congress", "senate", "ministry", "political"}, phrases: []string{"government service", "public policy", "national election", "political party", "local government", "city council", "state government", "voter registration", "presidential election", "federal government", "political news", "government agency", "public affairs", "elected official"}, keywords: []string{"election", "parliament", "minister", "legislation", "senator", "voter", "governor", "democrat", "republican", "lawmaker", "ballot", "congressional", "mayor", "cabinet", "bipartisan"}},

	// ---- Business & money ----
	{topic: "business and entrepreneurship", urlTerms: []string{"business", "startup", "entrepreneur", "founder", "smallbusiness", "entrepreneurship"}, phrases: []string{"small business", "business plan", "start a business", "business growth", "startup funding", "business strategy", "business idea", "business owner", "venture capital", "business model", "side hustle", "business coach"}, keywords: []string{"startup", "entrepreneur", "founder", "revenue", "investor", "venture", "b2b", "entrepreneurship", "bootstrapped", "ceo"}},
	{topic: "marketing and seo", urlTerms: []string{"marketing", "seo", "ppc", "branding", "advertising", "marketer", "digitalmarketing", "copywriting"}, phrases: []string{"search engine optimization", "digital marketing", "link building", "content marketing", "email marketing", "ppc campaign", "keyword research", "social media marketing", "marketing strategy", "lead generation", "growth marketing", "affiliate marketing", "marketing agency", "marketing automation", "brand awareness", "on page seo", "off page seo"}, keywords: []string{"backlink", "serp", "seo", "branding", "copywriting", "marketer", "ppc", "adwords", "sem", "affiliate", "funnel"}},
	{topic: "personal finance and investing", urlTerms: []string{"finance", "invest", "investing", "money", "stock", "wealth", "trading", "forex"}, phrases: []string{"personal finance", "stock market", "investment portfolio", "wealth management", "financial planning", "retirement savings", "credit score", "mutual fund", "stock trading", "financial advice", "passive income", "index fund", "trading strategy", "technical analysis", "financial freedom"}, keywords: []string{"dividend", "savings", "mortgage", "forex", "etf", "budgeting", "brokerage", "equity", "bond", "nasdaq", "sensex", "nifty", "trader", "bullish", "bearish"}},
	{topic: "banking and loans", urlTerms: []string{"bank", "banking", "loan", "lending", "creditunion"}, phrases: []string{"personal loan", "credit card", "savings account", "home loan", "online banking", "interest rate", "checking account", "credit union", "bank account", "debit card", "loan application", "car loan", "mobile banking", "wire transfer", "fixed deposit", "net banking", "emi calculator"}, keywords: []string{"bank", "loan", "deposit", "lender", "overdraft", "debit", "emi", "ifsc", "atm"}},
	{topic: "insurance", urlTerms: []string{"insurance", "insure", "insurer"}, phrases: []string{"insurance quote", "health insurance", "car insurance", "life insurance", "insurance claim", "insurance policy", "insurance premium", "home insurance", "travel insurance", "insurance agent", "insurance coverage", "term life", "auto insurance"}, keywords: []string{"insurance", "insurer", "deductible", "policyholder", "underwriting", "actuary", "insured", "reinsurance"}},
	{topic: "real estate", urlTerms: []string{"realestate", "property", "housing", "realty", "homes", "apartment", "condo", "realtor"}, phrases: []string{"property management", "home for sale", "rental property", "real estate agent", "mls listing", "open house", "apartment for rent", "real estate investment", "property listing", "house for sale", "commercial property", "buy a home", "real estate market", "property for sale", "flats for sale"}, keywords: []string{"realtor", "tenant", "landlord", "mortgage", "leasing", "bedroom", "condo", "townhouse", "sqft", "realty"}},
	{topic: "accounting and tax", urlTerms: []string{"accounting", "tax", "bookkeeping", "cpa", "payroll"}, phrases: []string{"tax return", "tax preparation", "business accounting", "bookkeeping service", "payroll service", "tax planning", "income tax", "tax filing", "gst filing", "vat registration", "financial statement", "accounting software", "chartered accountant", "tax consultant", "tax software"}, keywords: []string{"tax", "audit", "bookkeeping", "invoice", "accountant", "deduction", "payroll", "ledger", "gst", "vat", "cpa", "itr"}},

	// ---- Careers & learning ----
	{topic: "education and schools", urlTerms: []string{"education", "edu", "school", "university", "college", "academy", "learning", "course", "institute", "tutor", "classroom", "elearning"}, phrases: []string{"higher education", "online learning", "admission open", "student resource", "course and program", "study abroad", "scholarship program", "online course", "distance learning", "school admission", "exam preparation", "lesson plan", "academic year", "entrance exam", "board exam", "study material"}, keywords: []string{"curriculum", "tuition", "semester", "student", "professor", "scholarship", "campus", "exam", "syllabus", "lecture", "teacher", "classroom", "undergraduate", "faculty", "homework", "enrollment", "alumni"}},
	{topic: "careers and jobs", urlTerms: []string{"job", "career", "hiring", "recruiting", "staffing", "resume", "talent", "recruitment", "vacancy"}, phrases: []string{"job board", "job opening", "talent acquisition", "staffing agency", "resume tip", "interview question", "remote job", "job search", "job listing", "job opportunity", "career advice", "cover letter", "work from home", "job seeker", "entry level"}, keywords: []string{"resume", "recruiter", "vacancy", "employer", "salary", "internship", "applicant", "headhunter", "jobseeker", "cv"}},
	{topic: "legal services", urlTerms: []string{"law", "legal", "lawyer", "attorney", "litigation", "lawfirm", "advocate"}, phrases: []string{"law firm", "legal representation", "attorney at law", "legal counsel", "personal injury", "free consultation", "family law", "criminal defense", "legal advice", "immigration lawyer", "divorce lawyer", "legal service", "estate planning", "court case", "legal aid", "case evaluation"}, keywords: []string{"lawsuit", "court", "settlement", "counsel", "plaintiff", "defendant", "litigation", "lawyer", "attorney", "verdict", "paralegal", "barrister", "solicitor", "advocate", "judge"}},
	{topic: "science and research", urlTerms: []string{"science", "research", "physics", "biology", "chemistry", "astronomy"}, phrases: []string{"scientific research", "research paper", "peer reviewed", "space exploration", "quantum physics", "clinical research", "scientific study", "research institute", "scientific journal", "science news", "particle physics", "life science"}, keywords: []string{"scientist", "experiment", "physics", "chemistry", "biology", "astronomy", "nasa", "genome", "laboratory", "telescope", "molecule", "hypothesis", "quantum", "astrophysics", "geology", "isro", "cern"}},
	{topic: "history and culture", urlTerms: []string{"history", "heritage", "museum", "archaeology", "ancient", "historical", "genealogy"}, phrases: []string{"world war", "ancient history", "historical site", "cultural heritage", "history museum", "historical society", "medieval history", "world history", "historical event", "civil war", "cold war", "archaeological site"}, keywords: []string{"historical", "ancient", "empire", "dynasty", "archaeology", "museum", "medieval", "civilization", "renaissance", "monarch", "colonial"}},

	// ---- Industry & infrastructure ----
	{topic: "automotive", urlTerms: []string{"automotive", "vehicle", "car", "dealership", "auto", "motorcycle", "bike"}, phrases: []string{"car for sale", "vehicle inventory", "auto repair", "car dealership", "pre-owned vehicle", "car review", "electric vehicle", "used car", "car maintenance", "test drive", "oil change", "engine oil", "new car", "car price", "on road price", "car accessory"}, keywords: []string{"mileage", "horsepower", "sedan", "suv", "mechanic", "tire", "dealer", "hatchback", "torque", "carburetor", "brake", "chassis", "coupe", "drivetrain"}},
	{topic: "aviation and aerospace", urlTerms: []string{"aviation", "aerospace", "aircraft", "airline", "pilot", "drone"}, phrases: []string{"flight training", "private jet", "aircraft maintenance", "air traffic control", "commercial aviation", "pilot training", "flight school", "aviation news", "aerospace industry", "aircraft manufacturing", "charter flight", "airline industry", "drone pilot"}, keywords: []string{"aircraft", "airport", "boeing", "airbus", "drone", "aerospace", "avionics", "cockpit", "aviation", "helicopter", "airfield"}},
	{topic: "construction and contracting", urlTerms: []string{"construction", "contractor", "builder", "roofing", "plumbing", "electrician", "hvac", "plumber", "remodeling", "carpentry", "masonry"}, phrases: []string{"general contractor", "building contractor", "commercial construction", "residential construction", "roof repair", "home renovation", "construction company", "construction project", "building material", "concrete work", "civil engineering", "structural engineering", "home remodeling", "plumbing service", "hvac repair", "electrical service"}, keywords: []string{"renovation", "blueprint", "masonry", "plumber", "remodeling", "scaffolding", "roofing", "plumbing", "contractor", "concrete", "excavation", "drywall", "architect", "rebar", "hvac"}},
	{topic: "renewable energy", urlTerms: []string{"solar", "renewable", "energy", "greenenergy", "windpower"}, phrases: []string{"renewable energy", "solar panel installation", "clean energy", "wind turbine", "battery storage", "solar power", "solar panel", "energy efficiency", "solar inverter", "net metering", "wind energy", "green energy", "solar installer", "energy storage", "power plant"}, keywords: []string{"photovoltaic", "solar", "turbine", "inverter", "kilowatt", "hydro", "megawatt", "geothermal", "biomass", "hydropower", "kwh"}},
	{topic: "manufacturing and industry", urlTerms: []string{"manufacturing", "manufacturer", "industrial", "factory", "machinery", "steel", "fabrication", "machining", "oem", "foundry"}, phrases: []string{"manufacturing company", "industrial equipment", "cnc machining", "custom manufacturing", "production line", "quality control", "sheet metal", "injection molding", "industrial automation", "metal fabrication", "contract manufacturing", "industrial supplier", "assembly line", "raw material", "spare part"}, keywords: []string{"machinery", "fabrication", "foundry", "welding", "machining", "cnc", "lathe", "forging", "oem", "gasket", "alloy"}},
	{topic: "logistics and shipping", urlTerms: []string{"logistics", "freight", "cargo", "courier", "supplychain", "trucking", "shipping", "forwarding", "3pl"}, phrases: []string{"supply chain", "freight forwarding", "shipping and logistics", "last mile delivery", "track your shipment", "cargo service", "freight service", "warehouse management", "road transport", "third party logistics", "container shipping", "customs clearance", "air freight", "sea freight", "express delivery", "courier service", "order fulfillment"}, keywords: []string{"warehouse", "cargo", "fulfillment", "freight", "forwarder", "consignment", "customs", "logistic", "3pl", "trucker", "haulage", "shipper"}},
	{topic: "nonprofit and charity", urlTerms: []string{"charity", "foundation", "ngo", "donate", "nonprofit", "volunteer"}, phrases: []string{"make a donation", "non profit organization", "charitable giving", "volunteer opportunity", "fundraising campaign", "donate now", "nonprofit organization", "tax deductible donation", "our mission", "relief fund", "charitable trust"}, keywords: []string{"donate", "donation", "volunteer", "fundraiser", "charity", "humanitarian", "ngo", "nonprofit", "philanthropy", "donor", "beneficiary", "relief"}},

	// ---- Additional subjects ----
	{topic: "gambling and betting", urlTerms: []string{"casino", "bet", "betting", "poker", "lottery", "bingo", "sportsbook", "gambling", "slot"}, phrases: []string{"online casino", "sports betting", "slot machine", "live casino", "welcome bonus", "betting odds", "poker room", "casino game", "free spin"}, keywords: []string{"casino", "wager", "jackpot", "roulette", "blackjack", "odds", "bookmaker", "sportsbook", "slot", "gambling", "bettor"}},
	{topic: "dating and relationships", urlTerms: []string{"dating", "singles", "matrimony", "matrimonial", "romance", "matchmaking"}, phrases: []string{"online dating", "dating app", "find love", "relationship advice", "dating tip", "meet singles", "first date", "dating site", "long distance relationship"}, keywords: []string{"dating", "romantic", "soulmate", "matchmaking", "breakup", "flirt", "boyfriend", "girlfriend", "relationship"}},
	{topic: "languages and translation", urlTerms: []string{"language", "translate", "translation", "translator", "linguistics"}, phrases: []string{"learn english", "language learning", "language course", "translation service", "learn spanish", "grammar rule", "language lesson", "learn french", "learn german", "english speaking", "foreign language"}, keywords: []string{"grammar", "vocabulary", "pronunciation", "fluency", "translate", "translator", "dialect", "linguistics", "bilingual", "ielts", "toefl"}},
}

// ---------------------------------------------------------------------------
// "This page tells us nothing about the site's subject" detection.
// ---------------------------------------------------------------------------

// Blocking phrases that make a page unusable when found in a short title/meta
// or in a short body.
var unusableAnyPhrases = []string{
	"this domain is for sale", "domain is for sale", "domain may be for sale", "buy this domain",
	"this web page is parked", "domain parking", "parked free",
	"just a moment", "access denied", "attention required", "checking your browser",
	"please enable javascript", "enable javascript to continue", "sorry you have been blocked",
	"ddos protection by cloudflare", "403 forbidden", "404 not found", "page not found",
	"this account has been suspended", "account suspended",
	"welcome to nginx", "apache2 ubuntu default page", "default web server page",
}

// Phrases that only count when the BODY is short ("coming soon" can legitimately
// appear in the title or in the middle of a real, long page).
var unusableSoftPhrases = []string{
	"under construction", "coming soon", "website coming soon", "site under maintenance",
}

var (
	unusableAnyNorm  []string
	unusableSoftNorm []string
)

// URL tokens that carry no topical information (host labels AND path tokens).
var genericURLTokens = map[string]struct{}{
	"www": {}, "www2": {}, "m": {}, "amp": {}, "html": {}, "htm": {}, "php": {}, "aspx": {}, "index": {},
	"default": {}, "main": {}, "home": {}, "page": {}, "pages": {}, "post": {}, "posts": {}, "blog": {},
	"article": {}, "articles": {}, "category": {}, "categories": {}, "tag": {}, "tags": {}, "en": {},
	"us": {}, "uk": {}, "p": {}, "id": {}, "view": {}, "show": {}, "item": {}, "content": {}, "node": {},
	"web": {}, "site": {}, "website": {}, "wp": {}, "cgi": {}, "bin": {}, "uploads": {}, "static": {},
	"fr": {}, "de": {}, "es": {}, "it": {}, "pt": {}, "ru": {}, "ja": {}, "zh": {}, "ko": {}, "hi": {},
	"ar": {}, "nl": {}, "pl": {}, "tr": {}, "au": {}, "ca": {},
}

// Navigation words in the URL PATH say nothing about the subject: a restaurant's
// /careers or /events page must not score "careers and jobs". (Path only;
// hostnames like jobs.example.com are still honoured.)
var navPathTokens = map[string]struct{}{
	"about": {}, "contact": {}, "service": {}, "services": {}, "product": {}, "products": {},
	"shop": {}, "store": {}, "support": {}, "help": {}, "faq": {}, "privacy": {}, "terms": {},
	"legal": {}, "cookies": {}, "cookie": {}, "disclaimer": {}, "imprint": {}, "impressum": {},
	"policy": {}, "policies": {}, "login": {}, "signin": {}, "signup": {}, "register": {},
	"search": {}, "team": {}, "careers": {}, "career": {}, "jobs": {}, "events": {}, "event": {},
	"news": {}, "press": {}, "media": {}, "gallery": {}, "menu": {}, "pricing": {}, "download": {},
	"downloads": {}, "cart": {}, "checkout": {}, "account": {}, "sitemap": {}, "feed": {}, "rss": {},
	"author": {}, "authors": {}, "archive": {}, "archives": {}, "feedback": {}, "subscribe": {},
	"newsletter": {}, "unsubscribe": {},
}

// Subdomain labels (not the registrable label) that are infrastructure, e.g.
// dev.example.com is a staging server, not a software-development site.
var subdomainNoise = map[string]struct{}{
	"dev": {}, "staging": {}, "stage": {}, "test": {}, "testing": {}, "qa": {}, "uat": {}, "beta": {},
	"admin": {}, "mail": {}, "webmail": {}, "cdn": {}, "static": {}, "assets": {}, "img": {},
	"images": {}, "api": {}, "app": {}, "apps": {}, "secure": {}, "login": {}, "my": {}, "portal": {},
	"mobile": {}, "support": {}, "help": {},
}

// Last host labels that are topical signals rather than noise. Every entry must
// also exist as a urlTerm in some rule above.
var meaningfulTLDs = map[string]struct{}{
	"gov": {}, "edu": {}, "mil": {}, "ai": {}, "dev": {}, "tech": {}, "health": {}, "bank": {}, "law": {},
	"news": {}, "games": {}, "game": {}, "art": {}, "music": {}, "church": {}, "museum": {}, "school": {},
	"academy": {}, "legal": {}, "pet": {}, "travel": {}, "hotels": {}, "finance": {}, "design": {},
	"photography": {}, "wine": {}, "beer": {}, "coffee": {}, "fitness": {}, "yoga": {}, "fashion": {},
	"dental": {}, "insurance": {}, "lawyer": {}, "attorney": {}, "realty": {}, "clinic": {}, "doctor": {},
	"science": {}, "energy": {}, "solar": {}, "casino": {}, "poker": {}, "bet": {}, "dating": {},
}

// Second-level labels such as co.uk / com.au that should be dropped.
var secondLevelNoise = map[string]struct{}{"co": {}, "com": {}, "org": {}, "net": {}, "ac": {}}

// Whole-token overrides for hostnames the segmenter / substring matcher gets
// wrong. An empty slice means "credit nothing". Extend this as you find more.
var compoundOverrides = map[string][]string{
	"automobile": {"auto"}, "automobiles": {"auto"},
	"carpet": {}, "carpets": {}, "catalog": {}, "catalogue": {},
	"booking": {"travel"}, "bookings": {"travel"},
	"bankruptcy": {"legal"},
	"automation": {}, "automatic": {}, "automattic": {},
	"autodesk": {"design"}, "autocad": {"design"},
	"tripod": {},
}

// Filler words used only to help split compound hostnames ("dogtrainingtips").
var segFiller = []string{
	"the", "my", "our", "your", "best", "top", "online", "shop", "store", "pro", "hub", "world",
	"zone", "news", "guide", "tips", "training", "club", "center", "centre", "group", "info", "now",
	"central", "expert", "experts", "spot", "planet", "nation", "land", "place", "base", "point",
	"express", "direct", "plus", "one", "first", "global", "city", "life", "love", "lab", "labs",
	"team", "works", "company", "inc", "ltd", "service", "services", "solutions", "studio",
	"digital", "web", "net", "review", "reviews", "magazine", "blog", "portal", "tv", "radio",
	"free", "new", "good", "great", "smart", "easy", "quick", "fast", "super", "mega", "all", "and",
	"for", "uk", "us", "usa", "india", "london", "sale", "sales", "parts", "rental", "rentals",
	"deals", "outlet", "market", "mart", "depot", "house", "home", "land", "daily",
}

// ---------------------------------------------------------------------------
// Compiled rule set (built once at start-up)
// ---------------------------------------------------------------------------

type compiledTerm struct {
	text   string  // normalized, space separated
	weight float64 // 1/sqrt(number of topics listing this term)
	inside []int   // keywords only: indexes of this rule's phrases that contain the keyword
}

type compiledRule struct {
	topic    string
	phrases  []compiledTerm
	keywords []compiledTerm
}

type urlTermRef struct {
	rule   int
	weight float64
}

var (
	compiledRules []compiledRule
	urlTermIndex  map[string][]urlTermRef // exact tokens (term and term+"s") -> rules
	urlBaseTerms  []string                // base terms, longest first, for compound matching
	vocab         map[string]struct{}     // every n-gram worth counting
	vocabStarts   map[string]struct{}     // first words of vocab entries
	vocabForms    map[string][]string     // indexed singular and plural forms
	segWords      map[string]struct{}     // known words for splitting compound hostnames
)

func init() { compileRules() }

func compileRules() {
	type prepared struct{ urls, phrases, keywords []string }
	preps := make([]prepared, len(websiteTopicRules))
	termTopics := map[string]map[int]struct{}{}

	note := func(term string, rule int) {
		k := foldPlural(term)
		m := termTopics[k]
		if m == nil {
			m = map[int]struct{}{}
			termTopics[k] = m
		}
		m[rule] = struct{}{}
	}

	for i, r := range websiteTopicRules {
		p := prepared{
			urls:     dedupeTerms(r.urlTerms, true),
			phrases:  dedupeTerms(r.phrases, false),
			keywords: dedupeTerms(r.keywords, false),
		}
		preps[i] = p
		for _, t := range p.urls {
			note(t, i)
		}
		for _, t := range p.phrases {
			note(t, i)
		}
		for _, t := range p.keywords {
			note(t, i)
		}
	}

	weightOf := func(term string) float64 {
		n := len(termTopics[foldPlural(term)])
		if n < 1 {
			n = 1
		}
		return 1 / math.Sqrt(float64(n))
	}

	vocab = map[string]struct{}{}
	vocabStarts = map[string]struct{}{}
	vocabForms = map[string][]string{}
	addVocab := func(t string) {
		forms := pluralForms(t)
		vocabForms[t] = forms
		for _, v := range forms {
			vocab[v] = struct{}{}
			first := v
			if i := strings.IndexByte(v, ' '); i >= 0 {
				first = v[:i]
			}
			vocabStarts[first] = struct{}{}
		}
	}

	urlTermIndex = map[string][]urlTermRef{}
	urlBaseTerms = nil
	baseSeen := map[string]struct{}{}
	compiledRules = make([]compiledRule, len(websiteTopicRules))

	for i, p := range preps {
		cr := compiledRule{topic: websiteTopicRules[i].topic}
		for _, t := range p.urls {
			ref := urlTermRef{rule: i, weight: weightOf(t)}
			for _, form := range pluralForms(t) {
				urlTermIndex[form] = appendURLTermRef(urlTermIndex[form], ref)
			}
			if _, ok := baseSeen[t]; !ok {
				baseSeen[t] = struct{}{}
				urlBaseTerms = append(urlBaseTerms, t)
			}
		}
		for _, t := range p.phrases {
			cr.phrases = append(cr.phrases, compiledTerm{text: t, weight: weightOf(t)})
			addVocab(t)
		}
		for _, t := range p.keywords {
			cr.keywords = append(cr.keywords, compiledTerm{text: t, weight: weightOf(t)})
			addVocab(t)
		}
		// A keyword that is part of one of the same rule's phrases must not be
		// double counted when that phrase occurs ("pet care" must not also be "pet").
		for ki := range cr.keywords {
			k := &cr.keywords[ki]
			if strings.Contains(k.text, " ") {
				continue
			}
			fk := foldPlural(k.text)
			for pi, ph := range cr.phrases {
				for _, w := range strings.Fields(ph.text) {
					if foldPlural(w) == fk {
						k.inside = append(k.inside, pi)
						break
					}
				}
			}
		}
		compiledRules[i] = cr
	}

	unusableAnyNorm = unusableAnyNorm[:0]
	for _, t := range unusableAnyPhrases {
		n := topicNormalize(t)
		unusableAnyNorm = append(unusableAnyNorm, n)
		addVocab(n)
	}
	unusableSoftNorm = unusableSoftNorm[:0]
	for _, t := range unusableSoftPhrases {
		n := topicNormalize(t)
		unusableSoftNorm = append(unusableSoftNorm, n)
		addVocab(n)
	}

	sort.Slice(urlBaseTerms, func(i, j int) bool {
		if len(urlBaseTerms[i]) != len(urlBaseTerms[j]) {
			return len(urlBaseTerms[i]) > len(urlBaseTerms[j])
		}
		return urlBaseTerms[i] < urlBaseTerms[j]
	})

	buildSegWords()
}

func appendURLTermRef(refs []urlTermRef, ref urlTermRef) []urlTermRef {
	for _, existing := range refs {
		if existing.rule == ref.rule {
			return refs
		}
	}
	return append(refs, ref)
}

func buildSegWords() {
	segWords = make(map[string]struct{}, len(urlTermIndex)+len(vocab)+len(segFiller))
	for k := range urlTermIndex {
		segWords[k] = struct{}{}
	}
	for k := range vocab {
		if len(k) >= 2 && !strings.Contains(k, " ") {
			segWords[k] = struct{}{}
		}
	}
	for _, w := range segFiller {
		segWords[w] = struct{}{}
	}
}

// dedupeTerms normalizes terms and drops plural forms when their singular is listed.
func dedupeTerms(terms []string, noSpace bool) []string {
	seen := make(map[string]struct{}, len(terms))
	norm := make([]string, 0, len(terms))
	for _, t := range terms {
		n := topicNormalize(t)
		if noSpace {
			n = strings.ReplaceAll(n, " ", "")
		}
		if n == "" {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		norm = append(norm, n)
	}
	out := make([]string, 0, len(norm))
	for _, n := range norm {
		isPlural := false
		for _, candidate := range norm {
			if candidate == n {
				continue
			}
			for _, form := range pluralForms(candidate) {
				if form == n {
					isPlural = true
					break
				}
			}
			if isPlural {
				break
			}
		}
		if isPlural {
			continue
		}
		out = append(out, n)
	}
	return out
}

var irregularPluralForms = map[string]string{
	"analysis": "analyses", "basis": "bases", "child": "children", "crisis": "crises",
	"diagnosis": "diagnoses", "foot": "feet", "goose": "geese", "hypothesis": "hypotheses",
	"knife": "knives", "leaf": "leaves", "life": "lives", "man": "men",
	"mouse": "mice", "ox": "oxen", "person": "people", "thesis": "theses",
	"tooth": "teeth", "wife": "wives", "woman": "women", "wolf": "wolves",
}

func pluralForms(term string) []string {
	words := strings.Fields(term)
	if len(words) == 0 {
		return []string{term}
	}

	forms := []string{term}
	seen := map[string]struct{}{term: {}}
	for i, word := range words {
		plural, irregular := irregularPluralForms[word]
		if !irregular && i != len(words)-1 {
			continue
		}
		if !irregular {
			plural = pluralizeWord(word)
		}
		if plural == word {
			continue
		}

		parts := append([]string(nil), words...)
		parts[i] = plural
		form := strings.Join(parts, " ")
		if _, exists := seen[form]; exists {
			continue
		}
		seen[form] = struct{}{}
		forms = append(forms, form)
	}
	return forms
}

func pluralizeWord(word string) string {
	if plural, ok := irregularPluralForms[word]; ok {
		return plural
	}
	if len(word) > 1 && strings.HasSuffix(word, "y") {
		beforeY := word[len(word)-2]
		if !strings.ContainsRune("aeiou", rune(beforeY)) {
			return word[:len(word)-1] + "ies"
		}
	}
	if strings.HasSuffix(word, "s") || strings.HasSuffix(word, "x") ||
		strings.HasSuffix(word, "z") || strings.HasSuffix(word, "ch") ||
		strings.HasSuffix(word, "sh") {
		return word + "es"
	}
	return word + "s"
}

func foldPlural(t string) string {
	if len(t) > 3 && strings.HasSuffix(t, "s") && !strings.HasSuffix(t, "ss") {
		return t[:len(t)-1]
	}
	return t
}

// ---------------------------------------------------------------------------
// Text indexing: one pass over the text, counting only vocabulary n-grams.
// ---------------------------------------------------------------------------

type textIndex struct {
	counts map[string]int
	words  int
}

func buildIndex(text string, maxWords int) textIndex {
	tokens := strings.Fields(topicNormalize(text))
	if maxWords > 0 && len(tokens) > maxWords {
		tokens = tokens[:maxWords]
	}
	idx := textIndex{counts: make(map[string]int, 128), words: len(tokens)}
	for i, tok := range tokens {
		if _, ok := vocabStarts[tok]; !ok {
			continue
		}
		key := tok
		for n := 1; n <= maxPhraseWords && i+n <= len(tokens); n++ {
			if n > 1 {
				key += " " + tokens[i+n-1]
			}
			if _, ok := vocab[key]; ok {
				idx.counts[key]++
			}
		}
	}
	return idx
}

// count returns whole-word occurrences of a term and its indexed plural forms.
func (x textIndex) count(term string) int {
	forms, ok := vocabForms[term]
	if !ok {
		forms = pluralForms(term)
	}
	count := 0
	for _, form := range forms {
		count += x.counts[form]
	}
	return count
}

// ---------------------------------------------------------------------------
// URL handling
// ---------------------------------------------------------------------------

// urlTokens returns the topical tokens of a URL. Host tokens are grouped per
// label (hyphen parts together) so "machine-learning.io" can be recognised as
// the single term "machinelearning".
func urlTokens(rawURL string) (host [][]string, path []string) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return nil, nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return nil, nil
	}

	labels := strings.Split(strings.ToLower(u.Hostname()), ".")
	if len(labels) > 1 {
		last := labels[len(labels)-1]
		if _, keep := meaningfulTLDs[last]; !keep {
			labels = labels[:len(labels)-1]
			if len(labels) > 1 && len(last) == 2 {
				if _, noise := secondLevelNoise[labels[len(labels)-1]]; noise {
					labels = labels[:len(labels)-1]
				}
			}
		}
	}
	for i, l := range labels {
		if l == "" || strings.HasPrefix(l, "xn--") || isDigits(l) {
			continue
		}
		if _, generic := genericURLTokens[l]; generic {
			continue
		}
		if i < len(labels)-1 {
			if _, noise := subdomainNoise[l]; noise {
				continue
			}
		}
		var parts []string
		for _, tok := range strings.FieldsFunc(l, func(r rune) bool { return r == '-' || r == '_' }) {
			if tok != "" {
				parts = append(parts, tok)
			}
		}
		if len(parts) > 0 {
			host = append(host, parts)
		}
	}

	for _, tok := range strings.Fields(topicNormalize(u.Path)) {
		if _, generic := genericURLTokens[tok]; generic {
			continue
		}
		if _, nav := navPathTokens[tok]; nav {
			continue
		}
		if len(tok) < 2 || isDigits(tok) {
			continue
		}
		path = append(path, tok)
		if len(path) == 12 {
			break
		}
	}
	return host, path
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// ---------------------------------------------------------------------------
// Compound hostname handling
// ---------------------------------------------------------------------------

// segmentToken splits a token into known words using as few pieces as possible
// (pieces are at least 2 chars). It returns nil unless the WHOLE token is covered.
func segmentToken(tok string) []string {
	n := len(tok)
	if n < 3 || n > 40 {
		return nil
	}
	cost := make([]int, n+1)
	prev := make([]int, n+1)
	for i := range cost {
		cost[i] = -1
	}
	cost[0] = 0
	for end := 2; end <= n; end++ {
		for start := 0; start <= end-2; start++ {
			if cost[start] < 0 {
				continue
			}
			if _, ok := segWords[tok[start:end]]; !ok {
				continue
			}
			if c := cost[start] + 1; cost[end] < 0 || c < cost[end] {
				cost[end] = c
				prev[end] = start
			}
		}
	}
	if cost[n] < 0 {
		return nil
	}
	parts := make([]string, 0, cost[n])
	for e := n; e > 0; e = prev[e] {
		parts = append(parts, tok[prev[e]:e])
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return parts
}

func segmentable(s string) bool { return s == "" || segmentToken(s) != nil }

func creditPieces(pieces []string, base float64, accs []topicAcc) {
	seen := make(map[string]struct{}, len(pieces))
	for _, p := range pieces {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		for _, r := range urlTermIndex[p] {
			accs[r.rule].add(zoneURL, p, base*compoundLongFactor*r.weight)
		}
	}
}

// creditTokens credits a run of adjacent tokens. Adjacent tokens are first tried
// joined ("machine"+"learning" -> "machinelearning") so a multi-word url term is
// not split into its (misleading) parts ("learning" -> education).
func creditTokens(toks []string, base float64, accs []topicAcc) {
	for i := 0; i < len(toks); {
		joined := false
		for n := 3; n >= 2; n-- {
			if i+n > len(toks) {
				continue
			}
			j := strings.Join(toks[i:i+n], "")
			if _, ok := urlTermIndex[j]; ok {
				creditURLToken(j, base, accs)
				i += n
				joined = true
				break
			}
		}
		if joined {
			continue
		}
		creditURLToken(toks[i], base, accs)
		i++
	}
}

// creditURLToken matches one hostname/path token against url terms:
//  1. an exact match wins outright;
//  2. explicit overrides for known-bad words ("automobile", "carpet", "booking");
//  3. if the token splits completely into known words ("dogtrainingtips"),
//     the url terms among those words are credited;
//  4. otherwise the longest known terms are located inside the token, each
//     character consumed at most once; long hits whose leftover text is not made
//     of known words are penalised ("accidental" must not mean dental).
func creditURLToken(tok string, base float64, accs []topicAcc) {
	if refs, ok := urlTermIndex[tok]; ok {
		for _, r := range refs {
			accs[r.rule].add(zoneURL, tok, base*r.weight)
		}
		return
	}
	if o, ok := compoundOverrides[tok]; ok {
		creditPieces(o, base, accs)
		return
	}
	if parts := segmentToken(tok); parts != nil {
		creditPieces(parts, base, accs)
		return
	}
	var covered []bool
	for _, term := range urlBaseTerms {
		n := len(term)
		if n < 4 {
			break // sorted longest first
		}
		if n > len(tok) {
			continue
		}
		i := strings.Index(tok, term)
		if i < 0 {
			continue
		}
		factor := compoundLongFactor
		if n == 4 {
			if i != 0 {
				continue
			}
			factor = compoundShortFactor
		} else if !segmentable(tok[:i]) || !segmentable(tok[i+n:]) {
			factor *= unsegmentablePenalty
		}
		if covered == nil {
			covered = make([]bool, len(tok))
		}
		overlap := false
		for k := i; k < i+n; k++ {
			if covered[k] {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		for k := i; k < i+n; k++ {
			covered[k] = true
		}
		for _, r := range urlTermIndex[term] {
			accs[r.rule].add(zoneURL, term, base*factor*r.weight)
		}
	}
}

// ---------------------------------------------------------------------------
// Scoring
// ---------------------------------------------------------------------------

type zone int

const (
	zoneURL zone = iota
	zoneMeta
	zoneBody
)

type topicAcc struct {
	strong  float64 // url + meta evidence
	body    float64 // body evidence (capped later)
	terms   map[string]struct{}
	urlHit  bool
	metaHit bool
}

func (a *topicAcc) add(z zone, term string, pts float64) {
	switch z {
	case zoneBody:
		a.body += pts
	case zoneMeta:
		a.strong += pts
		a.metaHit = true
	default:
		a.strong += pts
		a.urlHit = true
	}
	if a.terms == nil {
		a.terms = make(map[string]struct{}, 8)
	}
	a.terms[term] = struct{}{}
}

func (a *topicAcc) scorePhrases(idx textIndex, terms []compiledTerm, weight float64, z zone) {
	for _, t := range terms {
		c := idx.count(t.text)
		if c == 0 {
			continue
		}
		if c > maxCountPerTerm {
			c = maxCountPerTerm
		}
		a.add(z, t.text, float64(c)*weight*t.weight)
	}
}

// scoreKeywords is like scorePhrases but ignores keyword occurrences that are
// already explained by one of the rule's own phrases.
func (a *topicAcc) scoreKeywords(idx textIndex, kws []compiledTerm, phrases []compiledTerm, weight float64, z zone) {
	for _, t := range kws {
		c := idx.count(t.text)
		if c == 0 {
			continue
		}
		for _, pi := range t.inside {
			c -= idx.count(phrases[pi].text)
		}
		if c <= 0 {
			continue
		}
		if c > maxCountPerTerm {
			c = maxCountPerTerm
		}
		a.add(z, t.text, float64(c)*weight*t.weight)
	}
}

func hasAny(x textIndex, phrases []string) bool {
	for _, p := range phrases {
		if x.count(p) > 0 {
			return true
		}
	}
	return false
}

func isUnusablePage(meta, body textIndex) bool {
	if meta.words <= 20 && hasAny(meta, unusableAnyNorm) {
		return true
	}
	return body.words < 150 && (hasAny(body, unusableAnyNorm) || hasAny(body, unusableSoftNorm))
}

// Classify returns up to maxWebsiteTopics genuine subject topics for a page.
func (WebsiteTopicClassifier) Classify(rawURL string, initialHTML []byte) []string {
	// Reuses the existing helper that extracts <meta>/<title> text and body text.
	metaText, bodyText, _ := classifierSignals(initialHTML)
	return classifyTopicText(rawURL, metaText, bodyText)
}

func classifyTopicText(rawURL, metaText, bodyText string) []string {
	hostLabels, pathToks := urlTokens(rawURL)
	var flat []string
	for _, parts := range hostLabels {
		flat = append(flat, parts...)
	}
	flat = append(flat, pathToks...)

	urlIdx := buildIndex(strings.Join(flat, " "), 0)
	metaIdx := buildIndex(metaText, 0)
	bodyIdx := buildIndex(bodyText, maxBodyWords)
	var headIdx textIndex
	useHead := bodyIdx.words > bodyHeadWords
	if useHead {
		headIdx = buildIndex(bodyText, bodyHeadWords)
	}

	if isUnusablePage(metaIdx, bodyIdx) {
		return []string{}
	}

	// No page text at all (fetch failed / empty document): fall back to the URL alone.
	urlOnly := metaIdx.words == 0 && bodyIdx.words == 0
	minScore := minTopicScore
	if urlOnly {
		minScore = urlOnlyMinScore
	}

	accs := make([]topicAcc, len(compiledRules))
	for _, parts := range hostLabels {
		creditTokens(parts, urlHostScore, accs)
	}
	creditTokens(pathToks, urlPathScore, accs)

	type scoredTopic struct {
		name  string
		score float64
	}
	scored := make([]scoredTopic, 0, 8)

	for i := range compiledRules {
		r := &compiledRules[i]
		a := &accs[i]
		a.scorePhrases(urlIdx, r.phrases, urlPhraseScore, zoneURL)
		a.scorePhrases(metaIdx, r.phrases, metaPhraseScore, zoneMeta)
		a.scoreKeywords(metaIdx, r.keywords, r.phrases, metaKeywordScore, zoneMeta)
		a.scorePhrases(bodyIdx, r.phrases, bodyPhraseScore, zoneBody)
		a.scoreKeywords(bodyIdx, r.keywords, r.phrases, bodyKeywordScore, zoneBody)
		if useHead {
			a.scorePhrases(headIdx, r.phrases, bodyPhraseScore*headBoost, zoneBody)
			a.scoreKeywords(headIdx, r.keywords, r.phrases, bodyKeywordScore*headBoost, zoneBody)
		}

		score := a.strong + math.Min(a.body, bodyScoreCap)
		if a.strong > 0 && a.body >= 3 {
			score *= agreementBonus
		}
		if score < minScore {
			continue
		}
		// Corroboration: two different terms, or the same term in both URL and
		// title/meta (or, with no page text, a URL hit).
		if len(a.terms) < 2 && !(a.urlHit && a.metaHit) && !(urlOnly && a.urlHit) {
			continue
		}
		scored = append(scored, scoredTopic{r.topic, score})
	}

	if len(scored) == 0 {
		return []string{}
	}

	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score == scored[j].score {
			return scored[i].name < scored[j].name
		}
		return scored[i].score > scored[j].score
	})

	// Relative cutoff: drop topics far weaker than the best one.
	best := scored[0].score
	topics := make([]string, 0, maxWebsiteTopics)
	for _, st := range scored {
		if st.score < best*relativeTopicCutoff {
			break
		}
		topics = append(topics, st.name)
		if len(topics) == maxWebsiteTopics {
			break
		}
	}
	return topics
}

// topicNormalize lowercases and keeps only [a-z0-9], collapsing everything else to single spaces.
func topicNormalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}
