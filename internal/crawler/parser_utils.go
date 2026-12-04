package crawler

import (
	"net/url"
	"sort"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

func boundedSortedKeys(values map[string]struct{}, limit int) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > limit {
		keys = keys[:limit]
	}
	return keys
}

func selectionText(selection *goquery.Selection) string {
	var text strings.Builder
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		if node.Type == html.TextNode {
			text.WriteString(node.Data)
			text.WriteByte(' ')
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	for _, node := range selection.Nodes {
		visit(node)
	}
	return text.String()
}

func absoluteHTTPURL(base *url.URL, reference string) string {
	ref, err := url.Parse(strings.TrimSpace(reference))
	if err != nil || ref.User != nil {
		return ""
	}
	absolute := base.ResolveReference(ref)
	if absolute.Scheme != "http" && absolute.Scheme != "https" {
		return ""
	}
	if absolute.Hostname() == "" {
		return ""
	}
	absolute.Fragment = ""
	absolute.RawFragment = ""
	return canonicalURL(absolute)
}

func compactText(value string, limit int) string {
	fields := strings.Fields(value)
	joined := strings.Join(fields, " ")
	runes := []rune(joined)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return joined
}

func hostOf(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func mapKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}
