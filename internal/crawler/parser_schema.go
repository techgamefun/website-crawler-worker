package crawler

import (
	"encoding/json"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

const (
	maxJSONLDScripts     = 20
	maxJSONLDScriptBytes = 64 * 1024
)

func extractJSONLDScripts(doc *goquery.Document) []string {
	scripts := make([]string, 0, 4)
	scriptsSeen := 0
	doc.Find("script[type]").EachWithBreak(func(_ int, script *goquery.Selection) bool {
		if !strings.EqualFold(strings.TrimSpace(script.AttrOr("type", "")), "application/ld+json") {
			return true
		}
		scriptsSeen++
		if scriptsSeen > maxJSONLDScripts {
			return false
		}
		content := strings.TrimSpace(script.Text())
		if content != "" && len(content) <= maxJSONLDScriptBytes {
			scripts = append(scripts, content)
		}
		return true
	})
	return scripts
}

func extractJSONLDSchemaTypes(doc *goquery.Document) []string {
	found := make(map[string]struct{})
	scriptsSeen := 0
	doc.Find("script[type]").EachWithBreak(func(_ int, script *goquery.Selection) bool {
		if !strings.EqualFold(strings.TrimSpace(script.AttrOr("type", "")), "application/ld+json") {
			return true
		}
		scriptsSeen++
		if scriptsSeen > maxJSONLDScripts {
			return false
		}
		content := strings.TrimSpace(script.Text())
		if len(content) == 0 || len(content) > maxJSONLDScriptBytes {
			return true
		}
		var value any
		if json.Unmarshal([]byte(content), &value) == nil {
			collectSchemaTypes(value, found)
		}
		return true
	})

	return boundedSortedKeys(found, maxSignalItems)
}

func extractMicrodataSchemaTypes(doc *goquery.Document) []string {
	found := make(map[string]struct{})
	doc.Find("[itemtype]").EachWithBreak(func(_ int, element *goquery.Selection) bool {
		if len(found) >= maxSignalItems {
			return false
		}
		for _, itemType := range strings.Fields(element.AttrOr("itemtype", "")) {
			if len(found) >= maxSignalItems {
				return false
			}
			if slash := strings.LastIndex(itemType, "/"); slash >= 0 {
				itemType = itemType[slash+1:]
			}
			if normalized := normalizeClassifierText(itemType); normalized != "" {
				found[normalized] = struct{}{}
			}
		}
		return true
	})
	return boundedSortedKeys(found, maxSignalItems)
}
