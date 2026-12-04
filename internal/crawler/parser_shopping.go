package crawler

import (
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

func extractFeatureTexts(selection *goquery.Selection) []string {
	texts := make([]string, 0, 8)
	seen := make(map[string]struct{})
	selection.EachWithBreak(func(_ int, element *goquery.Selection) bool {
		if len(texts) >= maxSignalItems {
			return false
		}
		text := compactText(selectionText(element), maxSignalTextRunes)
		key := normalizeClassifierText(text)
		if text != "" {
			if _, exists := seen[key]; !exists {
				seen[key] = struct{}{}
				texts = append(texts, text)
			}
		}
		return true
	})
	return texts
}

func extractCTATexts(doc *goquery.Document) []string {
	texts := make([]string, 0, 8)
	seen := make(map[string]struct{})
	doc.Find("button, [role='button'], a[href], input[type='button'], input[type='submit']").EachWithBreak(
		func(_ int, element *goquery.Selection) bool {
			if len(texts) >= maxSignalItems {
				return false
			}
			text := compactText(selectionText(element), maxSignalTextRunes)
			if strings.EqualFold(element.Get(0).Data, "input") {
				text = compactText(element.AttrOr("value", ""), maxSignalTextRunes)
			}
			normalized := normalizeClassifierText(text)
			for _, term := range []string{
				"add to cart", "add to bag", "buy now", "checkout", "pricing",
				"log in", "login", "sign in", "sign up", "book a demo",
				"start free trial", "subscribe", "contact sales",
			} {
				if strings.Contains(" "+normalized+" ", " "+term+" ") {
					if _, exists := seen[normalized]; !exists {
						seen[normalized] = struct{}{}
						texts = append(texts, text)
					}
					break
				}
			}
			return true
		},
	)
	return texts
}

func extractShoppingElements(
	doc *goquery.Document,
	pageURL *url.URL,
	ctaTexts []string,
) map[string]int {
	elements := make(map[string]int)

	doc.Find("[itemtype]").Each(func(_ int, element *goquery.Selection) {
		itemType := normalizeClassifierText(element.AttrOr("itemtype", ""))
		if strings.Contains(itemType, "product") {
			elements["product_schema"]++
		}
		if strings.Contains(itemType, "offer") {
			elements["offer_schema"]++
		}
	})
	elements["price_elements"] = doc.Find(
		"[itemprop='price'], [data-price], .price, [class*='price']",
	).Length()
	elements["quantity_inputs"] = doc.Find(
		"input[name*='quantity'], input[id*='quantity'], input[name*='qty'], input[id*='qty']",
	).Length()
	for _, cta := range ctaTexts {
		normalized := normalizeClassifierText(cta)
		if strings.Contains(normalized, "add to cart") || strings.Contains(normalized, "add to bag") {
			elements["add_to_cart_controls"]++
		}
	}

	doc.Find("a[href], form[action]").Each(func(_ int, element *goquery.Selection) {
		rawPath := element.AttrOr("href", "")
		if strings.EqualFold(element.Get(0).Data, "form") {
			rawPath = element.AttrOr("action", "")
		}
		target, err := url.Parse(rawPath)
		if err != nil {
			return
		}
		resolved := pageURL.ResolveReference(target)
		pathText := normalizeClassifierText(resolved.Path)
		if hasPathTerm(pathText, "cart") {
			elements["cart_links_or_forms"]++
		}
		if hasPathTerm(pathText, "checkout") {
			elements["checkout_links_or_forms"]++
		}
	})
	for name, count := range elements {
		if count == 0 {
			delete(elements, name)
		}
	}
	return elements
}
