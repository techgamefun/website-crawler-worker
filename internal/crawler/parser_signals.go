package crawler

import (
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

const (
	maxSignalItems     = 40
	maxSignalTextRunes = 160
)

func extractClassificationSignals(doc *goquery.Document, pageURL *url.URL) ClassificationSignals {
	signals := ClassificationSignals{
		PageTitle:               compactText(selectionText(doc.Find("title").First()), 512),
		MetaDescription:         extractMetaContent(doc, "name", "description", 2_000),
		OGTitle:                 extractMetaContent(doc, "property", "og:title", 512),
		OGDescription:           extractMetaContent(doc, "property", "og:description", 2_000),
		ArticleCount:            doc.Find("article").Length(),
		PasswordInputCount:      countPasswordInputs(doc),
		ShoppingElements:        make(map[string]int),
		HeadingTexts:            extractFeatureTexts(doc.Find("h1, h2")),
		FirstParagraphText:      extractFirstParagraph(doc),
		URLClassificationTerms:  extractURLClassificationTerms(pageURL),
		BodyClassificationTerms: extractBodyClassificationTerms(doc),
		NavLinkTexts:            extractFeatureTexts(doc.Find("nav a")),
		HeaderLinkTexts:         extractFeatureTexts(doc.Find("header a")),
		FooterLinkTexts:         extractFeatureTexts(doc.Find("footer a")),
		URLPathPatterns:         extractURLPathPatterns(pageURL),
	}

	doc.Find("meta").EachWithBreak(func(_ int, meta *goquery.Selection) bool {
		name := strings.TrimSpace(meta.AttrOr("name", ""))
		property := strings.TrimSpace(meta.AttrOr("property", ""))
		content := compactText(meta.AttrOr("content", ""), 256)
		if signals.OGType == "" && strings.EqualFold(property, "og:type") {
			signals.OGType = content
		}
		if signals.Generator == "" && strings.EqualFold(name, "generator") {
			signals.Generator = content
		}
		return signals.OGType == "" || signals.Generator == ""
	})

	signals.JSONLDScripts = extractJSONLDScripts(doc)
	signals.JSONLDSchemaTypes = extractJSONLDSchemaTypes(doc)
	signals.MicrodataSchemaTypes = extractMicrodataSchemaTypes(doc)
	signals.CTATexts = extractCTATexts(doc)
	signals.ShoppingElements = extractShoppingElements(doc, pageURL, signals.CTATexts)
	signals.MetaClassificationTerms = extractMetaClassificationTerms(signals)
	return signals
}

func extractFirstParagraph(doc *goquery.Document) string {
	paragraph := doc.Find("main p").First()
	if paragraph.Length() == 0 {
		paragraph = doc.Find("body p").First()
	}
	return compactText(selectionText(paragraph), 2_000)
}

func extractMetaContent(doc *goquery.Document, attribute, value string, limit int) string {
	var content string
	doc.Find("meta").EachWithBreak(func(_ int, meta *goquery.Selection) bool {
		if strings.EqualFold(strings.TrimSpace(meta.AttrOr(attribute, "")), value) {
			content = compactText(meta.AttrOr("content", ""), limit)
			return false
		}
		return true
	})
	return content
}

func extractURLClassificationTerms(pageURL *url.URL) []string {
	if pageURL == nil {
		return nil
	}
	urlText := normalizeClassifierText(pageURL.Hostname() + " " + pageURL.Path)
	found := make(map[string]struct{})
	for _, rule := range siteTypeRules {
		for _, term := range rule.urlTerms {
			normalized := normalizeClassifierText(term)
			if normalized != "" && strings.Contains(" "+urlText+" ", " "+normalized+" ") {
				found[normalized] = struct{}{}
			}
		}
	}
	return boundedSortedKeys(found, maxSignalItems)
}

func extractMetaClassificationTerms(signals ClassificationSignals) []string {
	metaText := normalizeClassifierText(strings.Join([]string{
		signals.PageTitle,
		signals.MetaDescription,
		signals.OGTitle,
		signals.OGDescription,
		strings.Join(signals.HeadingTexts, " "),
	}, " "))
	found := make(map[string]struct{})
	for _, rule := range siteTypeRules {
		for _, term := range rule.titleTerms {
			normalized := normalizeClassifierText(term)
			if normalized != "" && strings.Contains(" "+metaText+" ", " "+normalized+" ") {
				found[normalized] = struct{}{}
			}
		}
	}
	return boundedSortedKeys(found, maxSignalItems)
}

func extractBodyClassificationTerms(doc *goquery.Document) []string {
	body := doc.Find("body").Clone()
	body.Find("script, style, noscript, svg, template").Remove()
	bodyText := normalizeClassifierText(selectionText(body))
	found := make(map[string]struct{})
	for _, rule := range siteTypeRules {
		for _, term := range rule.bodyTerms {
			normalized := normalizeClassifierText(term)
			if normalized != "" && strings.Contains(" "+bodyText+" ", " "+normalized+" ") {
				found[normalized] = struct{}{}
			}
		}
	}
	return boundedSortedKeys(found, maxSignalItems)
}

func countPasswordInputs(doc *goquery.Document) int {
	count := 0
	doc.Find("input[type]").Each(func(_ int, input *goquery.Selection) {
		if strings.EqualFold(strings.TrimSpace(input.AttrOr("type", "")), "password") {
			count++
		}
	})
	return count
}

func extractURLPathPatterns(pageURL *url.URL) []string {
	if pageURL == nil {
		return nil
	}
	wanted := map[string]struct{}{
		"account": {}, "article": {}, "blog": {}, "cart": {}, "checkout": {},
		"community": {}, "docs": {}, "documentation": {}, "forum": {},
		"login": {}, "news": {}, "plans": {},
		"portfolio": {}, "pricing": {}, "product": {}, "products": {},
		"shop": {}, "signin": {}, "signup": {}, "store": {},
	}
	found := make(map[string]struct{})
	for _, segment := range strings.Split(pageURL.Path, "/") {
		normalized := normalizeClassifierText(segment)
		for _, token := range strings.Fields(normalized) {
			if _, ok := wanted[token]; ok {
				found["/"+token] = struct{}{}
			}
		}
	}
	return boundedSortedKeys(found, maxSignalItems)
}

func hasPathTerm(normalizedPath, term string) bool {
	for _, token := range strings.Fields(normalizeClassifierText(normalizedPath)) {
		if token == term {
			return true
		}
	}
	return false
}
