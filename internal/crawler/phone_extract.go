package crawler

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"golang.org/x/text/unicode/norm"

	"github.com/PuerkitoBio/goquery"
	"github.com/nyaruka/phonenumbers/v2"
)

const (
	defaultPhoneMinConfidence = 0.42
	maxPhoneCandidates        = 256
	maxPhoneMatcherTries      = 12

	phoneValidityWeight         = 0.42
	phoneStructuredSource       = 0.24
	phoneTextSource             = 0.08
	phoneExplicitRegionWeight   = 0.20
	phoneSignalRegionWeight     = 0.15
	phoneStructuredRegionWeight = 0.17
	phoneDefaultRegionWeight    = 0.10
	phoneFallbackRegionWeight   = 0.04
	phonePositiveContextBoost   = 0.08
	phoneNegativeContextCost    = 0.28
	phoneWeakContextCost        = 0.10
)

var (
	phoneCandidatePattern = regexp.MustCompile(
		`(?i)(?:\+|00|011)?[0-9](?:[0-9 \t().,\-–—−]{3,}[0-9])(?:[ \t]*(?:ext\.?|extension|x|#)[ \t]*[0-9]{1,8})?`,
	)
	phoneExtensionPattern = regexp.MustCompile(
		`(?i)(?:[ \t]*(?:ext\.?|extension|x|#)[ \t]*)([0-9]{1,8})[ \t]*$`,
	)
	phoneTrunkZeroPattern = regexp.MustCompile(`(?i)^(\+\d{1,3})\s*\(0\)\s*`)
	phoneDatePattern      = regexp.MustCompile(`^(?:\d{4}[-/.]?\d{2}[-/.]?\d{2}|\d{1,2}[-/.]\d{1,2}[-/.]\d{2,4})$`)
	phoneTimePattern      = regexp.MustCompile(`^\d{1,2}:\d{2}(?::\d{2})?$`)
	phoneIPPattern        = regexp.MustCompile(`^(?:\d{1,3}\.){3}\d{1,3}$`)
	phoneUUIDPattern      = regexp.MustCompile(`(?i)^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$`)
	phoneUUIDInContext    = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b`)
	phoneHexPattern       = regexp.MustCompile(`(?i)^(?:0x)?[0-9a-f]{12,}$`)
	phoneHexLetterPattern = regexp.MustCompile(`(?i)[a-f]`)
	phoneHexInContext     = regexp.MustCompile(`(?i)\b0x[0-9a-f]{12,}\b`)
	phoneIBANPattern      = regexp.MustCompile(`(?i)^[A-Z]{2}\d{2}[A-Z0-9]{11,30}$`)
	phoneIBANInContext    = regexp.MustCompile(`(?i)\b[A-Z]{2}\d{2}[A-Z0-9]{11,30}\b`)
	phoneVersionPattern   = regexp.MustCompile(`^\d+(?:\.\d+){2,}$`)
	phoneGBPostalPattern  = regexp.MustCompile(`^[A-Z]{1,2}\d[A-Z\d]?\s*\d[A-Z]{2}$`)
	phoneINPostalPattern  = regexp.MustCompile(`^\d{6}$`)
	phoneJPPostalPattern  = regexp.MustCompile(`^\d{3}-\d{4}$`)
	phonePricePattern     = regexp.MustCompile(`(?i)(?:[$€£¥₹]|R\$|د\.إ)\s*[\d,.]+|\b\d{1,3}(?:,\d{3})+(?:\.\d+)?\b`)
	phoneOrderContext     = regexp.MustCompile(`(?i)(?:\border\b|\bid\b|\bref(?:erence)?\b|\binvoice\b|\btracking\b|#)[^\r\n]{0,48}$`)
	phoneNegativeContext  = regexp.MustCompile(`(?i)\b(?:order|invoice|tracking|sku|serial|transaction|ticket|version|price|amount|reference|ref|id|isbn|iban|uuid|aadhaar|aadhar)\b`)
	phonePositiveContext  = regexp.MustCompile(`(?i)\b(?:call|tel|telephone|phone|whatsapp|contact|mobile|fax|téléphone|telefon|फ़ोन|फोन|رقم الهاتف|電話|телефон|telefone)\b`)
	phoneURLPattern       = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s<>]+`)
	phoneEntityPattern    = regexp.MustCompile(`&(?:#(?:[xX][0-9a-fA-F]+|[0-9]+)|[A-Za-z][A-Za-z0-9]+);?`)
)

// PhoneResult is a validated phone-number match. Offsets refer to byte
// positions in plain input or flattened visible DOM text; structured-only
// matches use -1.
type PhoneResult struct {
	E164       string  `json:"e164"`
	Region     string  `json:"region"`
	Type       string  `json:"type"`
	Extension  string  `json:"extension,omitempty"`
	Raw        string  `json:"raw"`
	Offset     int     `json:"offset"`
	Offsets    []int   `json:"offsets,omitempty"`
	Source     string  `json:"source"`
	Confidence float64 `json:"confidence"`
	Ambiguous  bool    `json:"ambiguous"`
}

type phonePageContext struct {
	pageURL string
	lang    string
	headers http.Header
}

type phoneOptions struct {
	defaultRegion string
	minConfidence float64
	pageContext   phonePageContext
}

// PhoneOption configures phone extraction.
type PhoneOption func(*phoneOptions)

// WithDefaultRegion sets the region used before contextual and global fallback.
func WithDefaultRegion(region string) PhoneOption {
	return func(options *phoneOptions) {
		options.defaultRegion = strings.ToUpper(strings.TrimSpace(region))
	}
}

// WithMinConfidence sets the inclusive minimum confidence for returned results.
func WithMinConfidence(confidence float64) PhoneOption {
	return func(options *phoneOptions) {
		if confidence >= 0 && confidence <= 1 {
			options.minConfidence = confidence
		}
	}
}

// WithPageContext supplies page URL, language, and HTTP headers as weak region
// signals. Headers are copied so callers may safely reuse or mutate theirs.
func WithPageContext(pageURL, lang string, headers http.Header) PhoneOption {
	var copiedHeaders http.Header
	if headers != nil {
		copiedHeaders = headers.Clone()
	}
	return func(options *phoneOptions) {
		options.pageContext.pageURL = pageURL
		options.pageContext.lang = lang
		if copiedHeaders != nil {
			options.pageContext.headers = copiedHeaders.Clone()
		}
	}
}

type phoneCandidate struct {
	raw     string
	context string
	source  string
	offset  int
	offsets []int
	region  string
}

type phoneRegionSignal struct {
	region string
	score  int
}

func defaultPhoneOptions(options ...PhoneOption) phoneOptions {
	config := phoneOptions{minConfidence: defaultPhoneMinConfidence}
	for _, option := range options {
		if option != nil {
			option(&config)
		}
	}
	return config
}

// ExtractPhoneResults extracts validated phone numbers from plain text.
func ExtractPhoneResults(text string, options ...PhoneOption) []PhoneResult {
	config := defaultPhoneOptions(options...)
	return extractPhoneCandidates(
		candidatesFromText(text),
		text,
		config,
		nil,
	)
}

// ExtractPhoneResultsFromHTML extracts structured and visible-text phone
// numbers from an HTML page.
func ExtractPhoneResultsFromHTML(pageHTML string, options ...PhoneOption) []PhoneResult {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(pageHTML))
	if err != nil {
		return nil
	}
	return extractPhoneResultsFromDocument(doc, options...)
}

func extractPhones(text string) []string {
	results := ExtractPhoneResults(text)
	phones := make([]string, 0, len(results))
	for _, result := range results {
		phones = append(phones, result.E164)
	}
	return phones
}

func extractPhoneResultsFromDocument(
	doc *goquery.Document,
	options ...PhoneOption,
) []PhoneResult {
	config := defaultPhoneOptions(options...)
	if config.pageContext.lang == "" {
		config.pageContext.lang, _ = doc.Find("html").First().Attr("lang")
	}

	var candidates []phoneCandidate
	candidates = append(candidates, extractStructuredPhoneCandidates(doc)...)
	body := doc.Find("body").First()
	if body.Length() == 0 {
		body = doc.Selection
	}
	text := visiblePhoneText(body)
	candidates = append(candidates, candidatesFromText(text)...)

	return extractPhoneCandidates(candidates, text, config, doc)
}

func extractStructuredPhoneCandidates(doc *goquery.Document) []phoneCandidate {
	var candidates []phoneCandidate
	add := func(raw, source, context, region string) {
		raw = strings.TrimSpace(html.UnescapeString(raw))
		if raw == "" {
			return
		}
		candidates = append(candidates, phoneCandidate{
			raw:     raw,
			context: context,
			source:  source,
			offset:  -1,
			region:  region,
		})
	}

	doc.Find("a[href], area[href]").Each(func(_ int, selection *goquery.Selection) {
		href, ok := selection.Attr("href")
		if !ok {
			return
		}
		trimmed := strings.TrimSpace(href)
		lower := strings.ToLower(trimmed)
		for _, scheme := range []string{"tel:", "callto:", "sms:"} {
			if strings.HasPrefix(lower, scheme) {
				value := trimmed[len(scheme):]
				if query := strings.IndexAny(value, "?#"); query >= 0 {
					value = value[:query]
				}
				if separator := strings.Index(value, ";"); separator >= 0 {
					parameters := strings.Split(value[separator+1:], ";")
					value = value[:separator]
					for _, parameter := range parameters {
						name, parameterValue, found := strings.Cut(parameter, "=")
						if found && strings.EqualFold(name, "ext") {
							value += " ext. " + parameterValue
						}
					}
				}
				value, _ = url.PathUnescape(value)
				add(value, "tel_link", selectionText(selection), "")
				return
			}
		}
		parsed, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(parsed.Hostname(), "wa.me") {
			return
		}
		value := strings.Trim(parsed.Path, "/")
		if value != "" && !strings.HasPrefix(value, "+") {
			value = "+" + value
		}
		add(value, "tel_link", selectionText(selection), "")
	})

	doc.Find(`script[type="application/ld+json"]`).Each(func(_ int, selection *goquery.Selection) {
		raw := selection.Text()
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		var data any
		if decoder.Decode(&data) != nil {
			return
		}
		walkJSONLDPhones(data, "", add)
	})

	doc.Find(`[itemprop~="telephone"], [itemprop~="faxNumber"], .tel, .telephone, .phone, .p-tel`).Each(
		func(_ int, selection *goquery.Selection) {
			value, _ := selection.Attr("content")
			if value == "" {
				value, _ = selection.Attr("href")
			}
			if value == "" {
				value = selectionText(selection)
			}
			add(value, "microdata", selectionText(selection), "")
		},
	)
	return candidates
}

func walkJSONLDPhones(value any, inheritedRegion string, add func(string, string, string, string)) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			walkJSONLDPhones(item, inheritedRegion, add)
		}
	case map[string]any:
		region := inheritedRegion
		for key, child := range typed {
			switch strings.ToLower(key) {
			case "addresscountry", "country":
				if inferred := regionFromJSONLDCountry(child); inferred != "" {
					region = inferred
				}
			case "address":
				if inferred := regionFromJSONLDAddress(child); inferred != "" {
					region = inferred
				}
			case "postalcode":
				if postalCode, ok := child.(string); ok {
					if inferred := regionFromPostalCode(postalCode); inferred != "" {
						region = inferred
					}
				}
			}
		}
		for key, child := range typed {
			switch strings.ToLower(key) {
			case "telephone", "faxnumber":
				if phone, ok := child.(string); ok {
					add(phone, "jsonld", "", region)
				}
			default:
				walkJSONLDPhones(child, region, add)
			}
		}
	}
}

func regionFromJSONLDCountry(value any) string {
	if country, ok := value.(string); ok {
		return regionFromCountryName(country)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	for key, child := range object {
		if strings.EqualFold(key, "name") {
			if country, ok := child.(string); ok {
				if region := regionFromCountryName(country); region != "" {
					return region
				}
			}
		}
	}
	return ""
}

func regionFromJSONLDAddress(value any) string {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if region := regionFromJSONLDAddress(item); region != "" {
				return region
			}
		}
	case map[string]any:
		for key, child := range typed {
			switch strings.ToLower(key) {
			case "addresscountry", "country":
				if region := regionFromJSONLDCountry(child); region != "" {
					return region
				}
			case "postalcode":
				if postalCode, ok := child.(string); ok {
					if region := regionFromPostalCode(postalCode); region != "" {
						return region
					}
				}
			case "address":
				if region := regionFromJSONLDAddress(child); region != "" {
					return region
				}
			}
		}
	}
	return ""
}

func visiblePhoneText(selection *goquery.Selection) string {
	var builder strings.Builder
	var visit func(*xhtml.Node)
	visit = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode {
			switch strings.ToLower(node.Data) {
			case "script", "style", "noscript", "template", "svg":
				return
			}
			if isPhoneBlockElement(node.Data) {
				builder.WriteByte('\n')
			}
		}
		if node.Type == xhtml.TextNode {
			builder.WriteString(node.Data)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
		if node.Type == xhtml.ElementNode && isPhoneBlockElement(node.Data) {
			builder.WriteByte('\n')
		}
	}
	for _, node := range selection.Nodes {
		visit(node)
	}
	return builder.String()
}

func isPhoneBlockElement(name string) bool {
	switch strings.ToLower(name) {
	case "br", "li", "td", "th", "p", "div", "tr":
		return true
	default:
		return false
	}
}

func candidatesFromText(text string) []phoneCandidate {
	normalized, offsets := normalizePhoneText(text)
	matches := phoneCandidatePattern.FindAllStringIndex(normalized, maxPhoneCandidates)
	candidates := make([]phoneCandidate, 0, len(matches))
	for _, match := range matches {
		start, end := match[0], match[1]
		if start >= end || (offsets != nil && (start >= len(offsets) || end > len(offsets))) {
			continue
		}
		rawStart, rawEnd := start, end
		if offsets != nil {
			rawStart = offsets[start]
			rawEnd = len(text)
			if end < len(offsets) {
				rawEnd = offsets[end]
			}
		}
		if rawStart < 0 || rawEnd > len(text) || rawStart >= rawEnd {
			continue
		}
		candidates = append(candidates, phoneCandidate{
			raw:     strings.TrimSpace(text[rawStart:rawEnd]),
			context: text[max(0, rawStart-80):min(len(text), rawEnd+48)],
			source:  "text",
			offset:  rawStart,
			offsets: []int{rawStart},
		})
	}
	return candidates
}

func normalizePhoneText(text string) (string, []int) {
	ascii := true
	for index := 0; index < len(text); index++ {
		if text[index] >= utf8.RuneSelf || text[index] == '&' {
			ascii = false
			break
		}
	}
	if ascii {
		return text, nil
	}

	decoded, sourceOffsets := decodePhoneEntities(text)
	var normalized strings.Builder
	offsets := make([]int, 0, len(decoded)+1)
	for index, current := range decoded {
		if current == 0x00ad || current == 0x200b || current == 0x200c ||
			current == 0x200d || current == 0x2060 || current == 0xfeff {
			continue
		}
		replacement := string(current)
		if current >= utf8.RuneSelf {
			replacement = norm.NFKC.String(replacement)
		}
		for _, value := range replacement {
			switch value {
			case '\u00a0', '\u2009', '\u202f', '\u2007', '\u2013', '\u2014', '\u2212':
				value = ' '
			}
			value = normalizePhoneDigit(value)
			var encoded [utf8.UTFMax]byte
			size := utf8.EncodeRune(encoded[:], value)
			normalized.Write(encoded[:size])
			for range size {
				offsets = append(offsets, sourceOffsets[index])
			}
		}
	}
	offsets = append(offsets, len(text))
	return normalized.String(), offsets
}

func decodePhoneEntities(text string) ([]rune, []int) {
	var decoded []rune
	var offsets []int
	cursor := 0
	appendSegment := func(segment string, start int) {
		for byteOffset, value := range segment {
			decoded = append(decoded, value)
			offsets = append(offsets, start+byteOffset)
		}
	}
	for _, match := range phoneEntityPattern.FindAllStringIndex(text, -1) {
		appendSegment(text[cursor:match[0]], cursor)
		entity := html.UnescapeString(text[match[0]:match[1]])
		appendSegment(entity, match[0])
		cursor = match[1]
	}
	appendSegment(text[cursor:], cursor)
	return decoded, offsets
}

func normalizePhoneDigit(value rune) rune {
	switch {
	case value >= '0' && value <= '9':
		return value
	case value >= '\u0660' && value <= '\u0669':
		return '0' + (value - '\u0660')
	case value >= '\u06f0' && value <= '\u06f9':
		return '0' + (value - '\u06f0')
	case value >= '\u0966' && value <= '\u096f':
		return '0' + (value - '\u0966')
	case value >= '\uff10' && value <= '\uff19':
		return '0' + (value - '\uff10')
	default:
		return value
	}
}

func extractPhoneCandidates(
	candidates []phoneCandidate,
	text string,
	config phoneOptions,
	doc *goquery.Document,
) []PhoneResult {
	if len(candidates) == 0 {
		return []PhoneResult{}
	}
	pageSignals := inferPhoneRegions(text, config, doc)
	sort.SliceStable(candidates, func(i, j int) bool {
		return phoneSourceWeight(candidates[i].source) >
			phoneSourceWeight(candidates[j].source)
	})
	candidates = coalescePhoneCandidates(candidates)

	resultsByNumber := make(map[string]int)
	var results []PhoneResult
	for _, candidate := range candidates {
		if isPhoneLookalike(candidate.raw, candidate.context) {
			continue
		}
		signals := append(
			append([]phoneRegionSignal(nil), pageSignals...),
			inferNearbyPhoneRegions(candidate.context)...,
		)
		parsed := parsePhoneCandidate(candidate, signals, config)
		if len(parsed) == 0 {
			continue
		}
		ambiguous := len(parsed) > 1
		sort.SliceStable(parsed, func(i, j int) bool {
			if parsed[i].regionScore == parsed[j].regionScore {
				return parsed[i].result.Region < parsed[j].result.Region
			}
			return parsed[i].regionScore > parsed[j].regionScore
		})
		best := parsed[0]
		best.result.Ambiguous = ambiguous
		best.result.Confidence = scorePhoneResult(
			candidate,
			best.regionScore,
			best.explicit,
			candidate.context,
		)
		if best.result.Confidence < config.minConfidence {
			continue
		}
		key := best.result.E164 + "|" + best.result.Extension
		if index, exists := resultsByNumber[key]; exists {
			existing := &results[index]
			existing.Offsets = appendUniqueInts(existing.Offsets, candidate.offsets)
			if best.result.Confidence > existing.Confidence {
				offsets := existing.Offsets
				priorOffset := existing.Offset
				*existing = best.result
				existing.Offsets = appendUniqueInts(existing.Offsets, offsets)
				if existing.Offset < 0 && priorOffset >= 0 {
					existing.Offset = priorOffset
				}
			}
			continue
		}
		if len(candidate.offsets) > 0 {
			best.result.Offsets = appendUniqueInts(nil, candidate.offsets)
			best.result.Offset = best.result.Offsets[0]
		} else {
			best.result.Offset = -1
		}
		resultsByNumber[key] = len(results)
		results = append(results, best.result)
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Offset != results[j].Offset {
			if results[i].Offset < 0 {
				return false
			}
			if results[j].Offset < 0 {
				return true
			}
			return results[i].Offset < results[j].Offset
		}
		return results[i].Confidence > results[j].Confidence
	})
	return results
}

func coalescePhoneCandidates(candidates []phoneCandidate) []phoneCandidate {
	merged := make([]phoneCandidate, 0, len(candidates))
	byKey := make(map[string]int, len(candidates))
	for _, candidate := range candidates {
		key := candidate.source + "|" + candidate.region + "|" +
			strings.TrimSpace(candidate.raw)
		if index, exists := byKey[key]; exists {
			current := &merged[index]
			current.offsets = appendUniqueInts(current.offsets, candidate.offsets)
			if current.offset < 0 && candidate.offset >= 0 {
				current.offset = candidate.offset
			}
			currentPositive := phonePositiveContext.MatchString(current.context)
			candidatePositive := phonePositiveContext.MatchString(candidate.context)
			currentNegative := phoneOrderContext.MatchString(
				strings.TrimSpace(contextBefore(current.context, current.raw)),
			)
			candidateNegative := phoneOrderContext.MatchString(
				strings.TrimSpace(contextBefore(candidate.context, candidate.raw)),
			)
			if (candidatePositive && !currentPositive) ||
				(candidateNegative == false && currentNegative) {
				current.context = candidate.context
			}
			continue
		}
		if candidate.offset >= 0 && len(candidate.offsets) == 0 {
			candidate.offsets = []int{candidate.offset}
		}
		byKey[key] = len(merged)
		merged = append(merged, candidate)
	}
	return merged
}

type parsedPhone struct {
	result      PhoneResult
	regionScore int
	explicit    bool
}

func parsePhoneCandidate(
	candidate phoneCandidate,
	signals []phoneRegionSignal,
	config phoneOptions,
) []parsedPhone {
	normalized, extension := splitPhoneExtension(
		normalizePhoneTextAndCandidate(candidate.raw),
	)
	international := normalizeInternationalPrefix(normalized)
	if len(digitsOnly(international)) < 7 {
		return nil
	}
	if trunk := phoneTrunkZeroPattern.FindStringSubmatchIndex(international); len(trunk) > 0 {
		international = international[:trunk[3]] + international[trunk[1]:]
	}
	explicit := strings.HasPrefix(international, "+")
	inferredIndiaPrefix := false
	digits := digitsOnly(international)
	if !explicit && len(digits) == 12 && strings.HasPrefix(digits, "91") {
		international = "+" + digits
		explicit = true
		inferredIndiaPrefix = true
		candidate.region = "IN"
	}
	regions := make([]phoneRegionSignal, 0, len(signals)+2)
	if candidate.region != "" {
		regions = append(regions, phoneRegionSignal{region: candidate.region, score: 1000})
	}
	if explicit {
		if !inferredIndiaPrefix {
			regions = append(regions, phoneRegionSignal{region: "ZZ", score: 1000})
		}
	} else {
		regions = append(regions, signals...)
	}
	seenRegions := make(map[string]struct{}, len(regions))
	for _, signal := range regions {
		seenRegions[signal.region] = struct{}{}
	}
	if !explicit {
		if strings.HasPrefix(digitsOnly(international), "91") &&
			len(digitsOnly(international)) == 12 {
			if _, exists := seenRegions["IN"]; !exists {
				regions = append(regions, phoneRegionSignal{region: "IN", score: 90})
				seenRegions["IN"] = struct{}{}
			}
		}
		if config.defaultRegion != "" {
			if _, exists := seenRegions[config.defaultRegion]; !exists {
				regions = append(regions, phoneRegionSignal{
					region: config.defaultRegion,
					score:  800,
				})
				seenRegions[config.defaultRegion] = struct{}{}
			}
		}
	}

	parsedByRegion := make(map[string]parsedPhone)
	addNumber := func(number *phonenumbers.PhoneNumber, regionHint string) {
		if number == nil || !phonenumbers.IsValidNumber(number) {
			return
		}
		if extension != "" {
			number.Extension = &extension
		}
		region := phonenumbers.GetRegionCodeForNumber(number)
		if region == "" || region == "001" {
			region = regionHint
		}
		result := PhoneResult{
			E164:      phonenumbers.Format(number, phonenumbers.E164),
			Region:    region,
			Type:      phoneTypeName(phonenumbers.GetNumberType(number)),
			Extension: extension,
			Raw:       candidate.raw,
			Offset:    candidate.offset,
			Source:    candidate.source,
		}
		parsedByRegion[region] = parsedPhone{
			result:      result,
			regionScore: regionScore(region, signals, config, candidate),
			explicit:    explicit && !inferredIndiaPrefix,
		}
	}
	for _, signal := range regions {
		if signal.region == "" {
			continue
		}
		for match := range phonenumbers.FindNumbersWithLeniency(
			international,
			signal.region,
			phonenumbers.VALID,
			maxPhoneMatcherTries,
		) {
			addNumber(match.Number(), signal.region)
			break
		}
	}
	if !explicit && len(parsedByRegion) == 0 {
		for region := range phonenumbers.GetSupportedRegions() {
			if region == "001" {
				continue
			}
			number, err := phonenumbers.Parse(international, region)
			if err != nil || !phonenumbers.IsValidNumber(number) {
				continue
			}
			addNumber(number, region)
		}
	}
	parsed := make([]parsedPhone, 0, len(parsedByRegion))
	for _, result := range parsedByRegion {
		parsed = append(parsed, result)
	}
	return parsed
}

func splitPhoneExtension(raw string) (string, string) {
	match := phoneExtensionPattern.FindStringSubmatchIndex(raw)
	if len(match) == 0 {
		return strings.TrimSpace(raw), ""
	}
	return strings.TrimSpace(raw[:match[0]]), raw[match[2]:match[3]]
}

func normalizeInternationalPrefix(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "–", "-")
	value = strings.ReplaceAll(value, "—", "-")
	value = strings.ReplaceAll(value, "−", "-")
	if strings.HasPrefix(value, "00") {
		return "+" + strings.TrimLeft(value[2:], " ")
	}
	if strings.HasPrefix(value, "011") {
		return "+" + strings.TrimLeft(value[3:], " ")
	}
	return value
}

func phoneTypeName(numberType phonenumbers.PhoneNumberType) string {
	switch numberType {
	case phonenumbers.MOBILE:
		return "mobile"
	case phonenumbers.FIXED_LINE:
		return "fixed"
	case phonenumbers.FIXED_LINE_OR_MOBILE:
		return "fixed_or_mobile"
	case phonenumbers.TOLL_FREE:
		return "toll_free"
	case phonenumbers.PREMIUM_RATE:
		return "premium"
	case phonenumbers.VOIP:
		return "voip"
	default:
		return "other"
	}
}

func scorePhoneResult(
	candidate phoneCandidate,
	resolution int,
	explicit bool,
	context string,
) float64 {
	score := phoneValidityWeight
	switch candidate.source {
	case "tel_link", "jsonld":
		score += phoneStructuredSource
	case "microdata":
		score += phoneStructuredSource * 0.9
	default:
		score += phoneTextSource
	}
	switch {
	case explicit:
		score += phoneExplicitRegionWeight
	case resolution >= 700:
		score += phoneDefaultRegionWeight
	case resolution >= 400:
		score += phoneStructuredRegionWeight
	case resolution >= 100:
		score += phoneSignalRegionWeight
	default:
		score += phoneFallbackRegionWeight
	}
	if phonePositiveContext.MatchString(context) {
		score += phonePositiveContextBoost
	}
	if phoneNegativeContext.MatchString(context) {
		score -= phoneWeakContextCost
	}
	return min(1, max(0, score))
}

func phoneSourceWeight(source string) float64 {
	switch source {
	case "tel_link":
		return 4
	case "jsonld":
		return 3
	case "microdata":
		return 2
	default:
		return 1
	}
}

func appendUniqueInt(values []int, value int) []int {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func appendUniqueInts(values, additions []int) []int {
	for _, value := range additions {
		values = appendUniqueInt(values, value)
	}
	return values
}

func inferPhoneRegions(
	text string,
	config phoneOptions,
	doc *goquery.Document,
) []phoneRegionSignal {
	scores := make(map[string]int)
	add := func(region string, score int) {
		region = strings.ToUpper(strings.TrimSpace(region))
		if region != "" && region != "001" {
			scores[region] += score
		}
	}
	addLanguage := func(language string, score int) {
		parts := strings.Split(strings.ReplaceAll(language, "_", "-"), "-")
		for _, part := range parts[1:] {
			if len(part) == 2 && phonenumbers.GetCountryCodeForRegion(strings.ToUpper(part)) > 0 {
				add(part, score)
				return
			}
		}
	}
	addLanguage(config.pageContext.lang, 180)
	for _, header := range []string{
		config.pageContext.headers.Get("Content-Language"),
		config.pageContext.headers.Get("Accept-Language"),
	} {
		addLanguage(strings.Split(header, ",")[0], 120)
	}
	if config.defaultRegion != "" {
		add(config.defaultRegion, 800)
	}
	if config.pageContext.pageURL != "" {
		if parsed, err := url.Parse(config.pageContext.pageURL); err == nil {
			host := strings.ToLower(parsed.Hostname())
			parts := strings.Split(host, ".")
			if len(parts) > 1 {
				tld := parts[len(parts)-1]
				if region := phoneTLDRegions[tld]; region != "" {
					add(region, 150)
				} else if len(tld) == 2 &&
					phonenumbers.GetCountryCodeForRegion(strings.ToUpper(tld)) > 0 {
					add(tld, 150)
				}
			}
		}
	}
	for _, symbol := range []struct {
		symbol  string
		regions []string
	}{
		{"R$", []string{"BR"}},
		{"د.إ", []string{"AE"}},
		{"₹", []string{"IN"}},
		{"£", []string{"GB"}},
		{"¥", []string{"JP", "CN"}},
		{"￥", []string{"JP", "CN"}},
		{"€", []string{"DE", "FR", "ES", "IT", "NL", "BE", "AT", "IE", "PT"}},
		{"$", []string{"US", "CA", "AU"}},
	} {
		if strings.Contains(text, symbol.symbol) {
			for _, region := range symbol.regions {
				add(region, 35)
			}
		}
	}
	if doc != nil {
		doc.Find(`[itemprop="addressCountry"], [itemprop="country-name"]`).Each(
			func(_ int, selection *goquery.Selection) {
				value, _ := selection.Attr("content")
				if value == "" {
					value = selectionText(selection)
				}
				add(regionFromCountryName(value), 500)
			},
		)
		doc.Find(`link[hreflang]`).Each(func(_ int, selection *goquery.Selection) {
			value, _ := selection.Attr("hreflang")
			addLanguage(value, 130)
		})
		doc.Find(`[itemprop="postalCode"], [itemprop="postal-code"]`).Each(
			func(_ int, selection *goquery.Selection) {
				value, _ := selection.Attr("content")
				if value == "" {
					value = selectionText(selection)
				}
				if region := regionFromPostalCode(value); region != "" {
					add(region, 35)
				}
			},
		)
	}
	if len(scores) == 0 {
		return nil
	}
	regions := make([]phoneRegionSignal, 0, len(scores))
	for region, score := range scores {
		regions = append(regions, phoneRegionSignal{region: region, score: score})
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].score == regions[j].score {
			return regions[i].region < regions[j].region
		}
		return regions[i].score > regions[j].score
	})
	return regions
}

func regionScore(
	region string,
	signals []phoneRegionSignal,
	config phoneOptions,
	candidate phoneCandidate,
) int {
	if candidate.region == region {
		return 1000
	}
	for _, signal := range signals {
		if signal.region == region {
			return signal.score
		}
	}
	if config.defaultRegion == region {
		return 800
	}
	return 0
}

var phoneTLDRegions = map[string]string{
	"ae": "AE", "at": "AT", "au": "AU", "br": "BR", "ca": "CA",
	"ch": "CH", "cn": "CN", "de": "DE", "es": "ES", "fr": "FR",
	"in": "IN", "it": "IT", "jp": "JP", "mx": "MX", "nl": "NL",
	"nz": "NZ", "uk": "GB", "us": "US",
}

var phoneCountryTerms = map[string]string{
	"united states": "US", "usa": "US", "canada": "CA",
	"united kingdom": "GB", "england": "GB", "london": "GB",
	"germany": "DE", "deutschland": "DE", "berlin": "DE",
	"india": "IN", "bharat": "IN", "mumbai": "IN",
	"brazil": "BR", "brasil": "BR", "são paulo": "BR",
	"united arab emirates": "AE", "uae": "AE", "dubai": "AE",
	"japan": "JP", "日本": "JP", "tokyo": "JP",
	"france": "FR", "paris": "FR", "australia": "AU",
	"mexico": "MX", "new zealand": "NZ", "switzerland": "CH",
}

func regionFromCountryName(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) == 2 && phonenumbers.GetCountryCodeForRegion(strings.ToUpper(value)) > 0 {
		return strings.ToUpper(value)
	}
	return phoneCountryTerms[value]
}

func regionFromPostalCode(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if phoneGBPostalPattern.MatchString(value) {
		return "GB"
	}
	if phoneINPostalPattern.MatchString(value) {
		return "IN"
	}
	if phoneJPPostalPattern.MatchString(value) {
		return "JP"
	}
	return ""
}

func normalizePhoneTextAndCandidate(raw string) string {
	normalized, _ := normalizePhoneText(raw)
	return strings.TrimSpace(normalized)
}

func digitsOnly(value string) string {
	var digits strings.Builder
	for _, character := range value {
		if unicode.IsDigit(character) {
			digits.WriteRune(normalizePhoneDigit(character))
		}
	}
	return digits.String()
}

func isPhoneLookalike(raw, context string) bool {
	normalized := normalizePhoneTextAndCandidate(raw)
	digits := digitsOnly(normalized)
	if digits == "" || isDegeneratePhoneDigits(digits) {
		return true
	}
	if !strings.HasPrefix(normalizeInternationalPrefix(normalized), "+") &&
		isUnixTimestampDigits(digits) {
		return true
	}
	if phoneOrderContext.MatchString(strings.TrimSpace(contextBefore(context, raw))) {
		return true
	}
	if candidateIsInURL(context, raw) {
		return true
	}
	compact := strings.ReplaceAll(normalized, " ", "")
	isHexIdentifier := phoneHexPattern.MatchString(compact) &&
		(strings.HasPrefix(strings.ToLower(compact), "0x") ||
			phoneHexLetterPattern.MatchString(compact))
	if phoneDatePattern.MatchString(normalized) || phoneTimePattern.MatchString(normalized) ||
		phoneIPPattern.MatchString(normalized) || phoneUUIDPattern.MatchString(normalized) ||
		phoneVersionPattern.MatchString(normalized) ||
		isHexIdentifier ||
		phoneUUIDInContext.MatchString(context) || phoneHexInContext.MatchString(context) ||
		phoneIBANInContext.MatchString(context) {
		return true
	}
	for _, iban := range phoneIBANInContext.FindAllString(context, -1) {
		if isValidIBAN(iban) {
			return true
		}
	}
	if phonePricePattern.MatchString(raw) || isCurrencyPriceContext(raw, context) {
		return true
	}
	if isLuhnValid(digits) && len(digits) >= 13 && len(digits) <= 19 {
		return true
	}
	if len(digits) == 12 && isVerhoeffValid(digits) {
		nationalForm := !strings.HasPrefix(normalizeInternationalPrefix(normalized), "+")
		lowerContext := strings.ToLower(context)
		aadhaarContext := strings.Contains(lowerContext, "aadhaar") ||
			strings.Contains(lowerContext, "aadhar") ||
			strings.Contains(lowerContext, "india")
		if aadhaarContext || (nationalForm && !phonePositiveContext.MatchString(context)) {
			return true
		}
	}
	if isISBN(digits) {
		return true
	}
	if phoneNegativeContext.MatchString(context) &&
		!phonePositiveContext.MatchString(context) {
		return true
	}
	if isUS555FictionalNumber(digits) {
		return true
	}
	return false
}

func contextBefore(context, raw string) string {
	if index := strings.Index(context, raw); index >= 0 {
		return context[:index]
	}
	return context
}

func candidateIsInURL(context, raw string) bool {
	candidateStart := strings.Index(context, raw)
	if candidateStart < 0 {
		return false
	}
	for _, match := range phoneURLPattern.FindAllStringIndex(context, -1) {
		if candidateStart >= match[0] && candidateStart < match[1] {
			return true
		}
	}
	return false
}

func isUnixTimestampDigits(digits string) bool {
	if len(digits) != 10 && len(digits) != 13 {
		return false
	}
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return false
	}
	if len(digits) == 10 {
		return value >= 1_000_000_000 && value < 2_000_000_000
	}
	return value >= 1_000_000_000_000 && value < 4_102_444_800_000
}

func inferNearbyPhoneRegions(context string) []phoneRegionSignal {
	lower := strings.ToLower(context)
	var regions []phoneRegionSignal
	for term, region := range phoneCountryTerms {
		if strings.Contains(lower, term) {
			regions = append(regions, phoneRegionSignal{region: region, score: 250})
		}
	}
	return regions
}

func isDegeneratePhoneDigits(digits string) bool {
	if len(digits) < 6 {
		return true
	}
	allSame := true
	for index := 1; index < len(digits); index++ {
		if digits[index] != digits[0] {
			allSame = false
			break
		}
	}
	if allSame {
		return true
	}
	for period := 1; period <= min(4, len(digits)/2); period++ {
		if len(digits)%period != 0 {
			continue
		}
		repeated := true
		for index := period; index < len(digits); index++ {
			if digits[index] != digits[index%period] {
				repeated = false
				break
			}
		}
		if repeated {
			return true
		}
	}
	for index := 1; index < len(digits); index++ {
		if (digits[index]-digits[index-1]+10)%10 != 1 {
			break
		}
		if index == len(digits)-1 {
			return true
		}
	}
	for index := 1; index < len(digits); index++ {
		if (digits[index-1]-digits[index]+10)%10 != 1 {
			return false
		}
	}
	return true
}

func isCurrencyPriceContext(raw, context string) bool {
	index := strings.Index(context, raw)
	if index < 0 {
		return false
	}
	start := max(0, index-12)
	prefix := context[start:index]
	return strings.ContainsAny(prefix, "$€£¥₹,") ||
		strings.Contains(prefix, "R$") || strings.Contains(prefix, "د.إ")
}

func isUS555FictionalNumber(digits string) bool {
	if len(digits) == 11 && strings.HasPrefix(digits, "1") {
		digits = digits[1:]
	}
	return len(digits) == 10 && digits[3:6] == "555" && strings.HasPrefix(digits[6:], "01")
}

func isLuhnValid(value string) bool {
	sum := 0
	double := false
	for index := len(value) - 1; index >= 0; index-- {
		digit := int(value[index] - '0')
		if double {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
		double = !double
	}
	return len(value) > 0 && sum%10 == 0
}

func isVerhoeffValid(value string) bool {
	d := [10][10]int{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
		{1, 2, 3, 4, 0, 6, 7, 8, 9, 5},
		{2, 3, 4, 0, 1, 7, 8, 9, 5, 6},
		{3, 4, 0, 1, 2, 8, 9, 5, 6, 7},
		{4, 0, 1, 2, 3, 9, 5, 6, 7, 8},
		{5, 9, 8, 7, 6, 0, 4, 3, 2, 1},
		{6, 7, 5, 8, 9, 1, 0, 4, 3, 2},
		{7, 8, 9, 5, 6, 2, 1, 0, 4, 3},
		{8, 9, 6, 4, 7, 3, 2, 1, 0, 5},
		{9, 5, 7, 6, 8, 4, 3, 2, 1, 0},
	}
	p := [8][10]int{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9},
		{1, 5, 7, 6, 2, 8, 3, 0, 9, 4},
		{5, 8, 0, 3, 7, 9, 6, 1, 4, 2},
		{8, 9, 1, 6, 0, 4, 3, 5, 2, 7},
		{9, 4, 5, 3, 1, 2, 6, 8, 7, 0},
		{4, 2, 8, 6, 5, 7, 3, 9, 0, 1},
		{2, 7, 9, 3, 8, 0, 6, 4, 1, 5},
		{7, 0, 4, 6, 9, 1, 3, 2, 5, 8},
	}
	c := 0
	for index := 0; index < len(value); index++ {
		digit := int(value[len(value)-1-index] - '0')
		c = d[c][p[index%8][digit]]
	}
	return c == 0
}

func isISBN(value string) bool {
	if len(value) == 13 {
		sum := 0
		for index := range value {
			digit := int(value[index] - '0')
			if index%2 == 1 {
				digit *= 3
			}
			sum += digit
		}
		return sum%10 == 0
	}
	if len(value) == 10 {
		sum := 0
		for index := 0; index < 10; index++ {
			sum += (10 - index) * int(value[index]-'0')
		}
		return sum%11 == 0
	}
	return false
}

func isValidIBAN(value string) bool {
	if len(value) < 15 || len(value) > 34 || !phoneIBANPattern.MatchString(value) {
		return false
	}
	rotated := value[4:] + value[:4]
	remainder := 0
	for _, character := range rotated {
		if character >= 'A' && character <= 'Z' {
			for _, digit := range strconv.Itoa(int(character-'A') + 10) {
				remainder = (remainder*10 + int(digit-'0')) % 97
			}
		} else {
			remainder = (remainder*10 + int(character-'0')) % 97
		}
	}
	return remainder == 1
}
