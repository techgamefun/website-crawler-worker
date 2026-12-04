package crawler

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
)

const (
	maxLinksPerPage   = 100
	maxLinkURLRunes   = 2_048
	maxLinkLabelRunes = 256
)

var socialHosts = []string{
	"facebook.com", "instagram.com", "linkedin.com", "pinterest.com",
	"tiktok.com", "twitter.com", "x.com", "youtube.com",
}

type parsedLinks struct {
	links      []Link
	emails     []string
	socialURLs []string
	phones     []string
	company    [][2]string
}

func extractPageLinks(
	doc *goquery.Document,
	baseURL *url.URL,
	text string,
	phoneResults []PhoneResult,
) parsedLinks {
	links := make([]Link, 0, 16)
	emails := make(map[string]struct{})
	social := make(map[string]struct{})
	phones := make(map[string]struct{})
	company := make([][2]string, 0, 16)
	doc.Find("a[href]").EachWithBreak(func(_ int, selection *goquery.Selection) bool {
		if len(links) >= maxLinksPerPage {
			return false
		}
		href, ok := selection.Attr("href")
		if !ok {
			return true
		}
		href = strings.TrimSpace(href)
		switch {
		case strings.HasPrefix(strings.ToLower(href), "mailto:"):
			for _, email := range emailPattern.FindAllString(href[len("mailto:"):], -1) {
				emails[strings.ToLower(email)] = struct{}{}
			}
			return true
		case strings.HasPrefix(strings.ToLower(href), "tel:"):
			return true
		}

		absolute := absoluteHTTPURL(baseURL, href)
		if absolute == "" || utf8.RuneCountInString(absolute) > maxLinkURLRunes {
			return true
		}
		label := compactText(selectionText(selection), maxLinkLabelRunes)
		links = append(links, Link{URL: absolute, Label: label})
		host := hostOf(absolute)
		if isSocialHost(host) {
			social[absolute] = struct{}{}
		} else {
			company = append(company, [2]string{absolute, label})
		}
		return true
	})

	for _, email := range emailPattern.FindAllString(text, -1) {
		emails[strings.ToLower(email)] = struct{}{}
	}
	for _, phone := range phoneResults {
		phones[phone.E164] = struct{}{}
	}

	return parsedLinks{
		links:      links,
		emails:     mapKeys(emails),
		socialURLs: mapKeys(social),
		phones:     mapKeys(phones),
		company:    company,
	}
}

func isSocialHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, social := range socialHosts {
		if host == social || strings.HasSuffix(host, "."+social) {
			return true
		}
	}
	return false
}
