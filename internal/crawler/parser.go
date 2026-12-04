package crawler

import (
	"bytes"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/andybalholm/cascadia"
)

const (
	maxPageTextRunes = 20_000
	maxHeadingCount  = 100
	maxHeadingRunes  = 256
	maxSelectorRunes = 256
	maxSelectedRunes = 2_000
)

type parsedPage struct {
	page        Page
	emails      []string
	socialURLs  []string
	phones      []string
	company     [][2]string
	jsShell     bool
	scriptCount int
}

func compileSelectors(selectors map[string]string) (map[string]cascadia.Selector, error) {
	compiled := make(map[string]cascadia.Selector, len(selectors))
	for name, expression := range selectors {
		if utf8.RuneCountInString(expression) > maxSelectorRunes {
			return nil, fmt.Errorf("selector %q is too long", name)
		}
		matcher, err := cascadia.Compile(expression)
		if err != nil {
			return nil, fmt.Errorf("selector %q is invalid", name)
		}
		compiled[name] = matcher
	}
	return compiled, nil
}

func parseHTML(fetched FetchedPage, selectors map[string]cascadia.Selector) (parsedPage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(fetched.Body))
	if err != nil {
		return parsedPage{}, fmt.Errorf("invalid HTML")
	}
	baseURL, err := url.Parse(fetched.URL)
	if err != nil {
		return parsedPage{}, fmt.Errorf("invalid response URL")
	}

	classificationSignals := extractClassificationSignals(doc, baseURL)
	language := pageLanguage(doc)
	phoneResults := extractPhoneResultsFromDocument(
		doc,
		WithPageContext(fetched.URL, language, nil),
	)
	scriptCount := doc.Find("script").Length()
	doc.Find("script, style, noscript, svg, template").Remove()
	body := doc.Find("body").First()
	if body.Length() == 0 {
		body = doc.Selection
	}
	text := compactText(selectionText(body), maxPageTextRunes)
	title := compactText(selectionText(doc.Find("title").First()), 512)
	description, _ := doc.Find(`meta[name="description"], meta[property="og:description"]`).First().Attr("content")
	description = compactText(description, 2_000)
	canonical := ""
	if href, ok := doc.Find(`link[rel~="canonical"]`).First().Attr("href"); ok {
		canonical = absoluteHTTPURL(baseURL, href)
	}

	headings := make([]string, 0, 8)
	doc.Find("h1, h2, h3, h4, h5, h6").EachWithBreak(func(_ int, selection *goquery.Selection) bool {
		if len(headings) >= maxHeadingCount {
			return false
		}
		if value := compactText(selectionText(selection), maxHeadingRunes); value != "" {
			headings = append(headings, value)
		}
		return true
	})
	links := extractPageLinks(doc, baseURL, text, phoneResults)

	selected := make(map[string]string, len(selectors))
	for name, matcher := range selectors {
		selected[name] = compactText(selectionText(doc.FindMatcher(matcher)), maxSelectedRunes)
	}

	ids := make(map[string]struct{})
	doc.Find("div[id], main[id], section[id]").Each(func(_ int, selection *goquery.Selection) {
		if id, ok := selection.Attr("id"); ok {
			ids[strings.ToLower(id)] = struct{}{}
		}
	})
	_, hasRoot := ids["root"]
	_, hasApp := ids["app"]
	_, hasNext := ids["__next"]
	jsShell := utf8.RuneCountInString(text) < 40 &&
		scriptCount > 0 && (hasRoot || hasApp || hasNext)

	return parsedPage{
		page: Page{
			URL:                   fetched.URL,
			StatusCode:            fetched.StatusCode,
			Title:                 title,
			MetaDescription:       description,
			Language:              language,
			Headings:              headings,
			CanonicalURL:          canonical,
			Text:                  text,
			Links:                 links.links,
			Selected:              selected,
			ClassificationSignals: &classificationSignals,
		},
		emails:      links.emails,
		socialURLs:  links.socialURLs,
		phones:      links.phones,
		company:     links.company,
		jsShell:     jsShell,
		scriptCount: scriptCount,
	}, nil
}

func pageLanguage(doc *goquery.Document) string {
	language, _ := doc.Find("html").First().Attr("lang")
	if strings.TrimSpace(language) == "" {
		for _, selector := range []string{
			`meta[http-equiv="content-language"]`,
			`meta[name="language"]`,
		} {
			language, _ = doc.Find(selector).First().Attr("content")
			if strings.TrimSpace(language) != "" {
				break
			}
		}
	}
	return compactText(language, 35)
}

func shouldFallbackToBrowser(page parsedPage) bool {
	return page.jsShell || strings.TrimSpace(page.page.Text) == ""
}
