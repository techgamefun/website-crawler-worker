package crawler_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
	"github.com/nyaruka/phonenumbers/v2"

	. "website-crawler-worker/internal/crawler"
)

func TestExtractPhoneResultsInternationalRegions(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		e164   string
		region string
	}{
		{"United States", "+1 650 253 0000", "+16502530000", "US"},
		{"United Kingdom", "+44 20 7031 3000", "+442070313000", "GB"},
		{"India", "+91 98765 43210", "+919876543210", "IN"},
		{"Germany", "+49 30 12345678", "+493012345678", "DE"},
		{"Brazil", "+55 11 91234 5678", "+5511912345678", "BR"},
		{"UAE", "+971 50 123 4567", "+971501234567", "AE"},
		{"Japan", "+81 3 1234 5678", "+81312345678", "JP"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			results := ExtractPhoneResults("Contact phone: " + test.input)
			if len(results) != 1 {
				t.Fatalf("got %d results: %#v", len(results), results)
			}
			if results[0].E164 != test.e164 || results[0].Region != test.region {
				t.Fatalf("got %s (%s), want %s (%s)", results[0].E164, results[0].Region, test.e164, test.region)
			}
			if results[0].Type == "" || results[0].Confidence <= 0 {
				t.Fatalf("incomplete result: %#v", results[0])
			}
		})
	}
}

func TestExtractPhoneResultsUsesDefaultAndPageRegions(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		options []PhoneOption
		want    string
		region  string
	}{
		{
			name:    "US default",
			input:   "Call 650 253 0000",
			options: []PhoneOption{WithDefaultRegion("US")},
			want:    "+16502530000",
			region:  "US",
		},
		{
			name:    "UK page language and TLD",
			input:   "Telephone 020 7031 3000",
			options: []PhoneOption{WithPageContext("https://example.co.uk", "en-GB", nil)},
			want:    "+442070313000",
			region:  "GB",
		},
		{
			name:    "India calling code without plus",
			input:   "Contact 919876543210",
			options: []PhoneOption{WithPageContext("https://example.in", "en-IN", nil)},
			want:    "+919876543210",
			region:  "IN",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			results := ExtractPhoneResults(test.input, test.options...)
			if len(results) == 0 {
				t.Fatal("expected a valid phone result")
			}
			if results[0].E164 != test.want || results[0].Region != test.region {
				t.Fatalf("got %s (%s), want %s (%s)", results[0].E164, results[0].Region, test.want, test.region)
			}
		})
	}
}

func TestExtractPhoneResultsInternationalDialPrefixesAndTrunkZero(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		region string
	}{
		{"international 00", "0044 20 7031 3000", ""},
		{"international 011", "011 44 20 7031 3000", "US"},
		{"UK trunk zero", "+44 (0)20 7031 3000", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := []PhoneOption{WithMinConfidence(0)}
			if test.region != "" {
				options = append(options, WithDefaultRegion(test.region))
			}
			results := ExtractPhoneResults(test.input, options...)
			if len(results) != 1 || results[0].E164 != "+442070313000" {
				t.Fatalf("unexpected result: %#v", results)
			}
		})
	}
}

func TestExtractPhoneResultsExtensions(t *testing.T) {
	for _, suffix := range []string{"ext. 42", "x42", "#42", "extension 42"} {
		t.Run(suffix, func(t *testing.T) {
			results := ExtractPhoneResults("+1 650 253 0000 " + suffix)
			if len(results) != 1 || results[0].Extension != "42" {
				t.Fatalf("extension was not retained: %#v", results)
			}
		})
	}
}

func TestExtractPhoneResultsPhoneLinksAndRegionSignals(t *testing.T) {
	page := `<html><head>
		<link rel="alternate" hreflang="en-GB" href="/en-gb">
	</head><body>
		<a href="callto:+44-20-7031-3000">Call</a>
		<a href="sms:+44-20-7031-3000">Text us</a>
		<a href="https://wa.me/442070313000">WhatsApp</a>
		<p>Our London office contact is 020 7031 3000.</p>
	</body></html>`
	results := ExtractPhoneResultsFromHTML(page, WithMinConfidence(0))
	if len(results) != 1 || results[0].E164 != "+442070313000" {
		t.Fatalf("phone links were not normalized/deduped: %#v", results)
	}
	if results[0].Source != "tel_link" || len(results[0].Offsets) != 1 {
		t.Fatalf("unexpected structured/source metadata: %#v", results[0])
	}
}

func TestExtractPhoneResultsAddressCountryAndPostalRegionSignals(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "structured address country",
			html: `<html><body>
				<span itemprop="addressCountry">Germany</span>
				<span itemprop="telephone">030 12345678</span>
			</body></html>`,
			want: "+493012345678",
		},
		{
			name: "structured UK postal code",
			html: `<html><body>
				<span itemprop="postalCode">SW1A 1AA</span>
				<p>Telephone 020 7031 3000</p>
			</body></html>`,
			want: "+442070313000",
		},
		{
			name: "currency signal",
			html: `<html><body>
				<p>Prices ₹1,000. Contact 98765 43218.</p>
			</body></html>`,
			want: "+919876543218",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			results := ExtractPhoneResultsFromHTML(test.html, WithMinConfidence(0))
			if len(results) == 0 || results[0].E164 != test.want {
				t.Fatalf("got %#v, want %s", results, test.want)
			}
		})
	}
}

func TestExtractPhoneResultsDoesNotJoinDOMBlockElements(t *testing.T) {
	page := `<html><body>
		<div>650 253</div><div>0000</div>
		<p>650 253</p><p>0000</p>
		<li>650 253</li><li>0000</li>
		<table><tr><td>650 253</td><th>0000</th></tr></table>
		<span>650 253<br>0000</span>
	</body></html>`
	if results := ExtractPhoneResultsFromHTML(page); len(results) != 0 {
		t.Fatalf("merged a phone number across block boundaries: %#v", results)
	}
}

func TestExtractPhoneResultsRejectsLookalikes(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"date", "2026-11-28"},
		{"compact date", "20261128"},
		{"time", "10:30:45"},
		{"unix timestamp", "1735689600"},
		{"price", "Total: $1,234,567.89"},
		{"price without currency", "Price 1,234,567.89"},
		{"version", "Release 1.2.345"},
		{"IP address", "192.168.123.123"},
		{"Luhn-valid card", "4111 1111 1111 1111"},
		{"Aadhaar checksum", "Aadhaar: 234567890125"},
		{"ISBN", "ISBN 9780306406157"},
		{"IBAN", "Account GB82WEST12345698765432"},
		{"UUID", "ID 12345678-1234-4234-8234-123456789abc"},
		{"hex identifier", "0xdeadbeef12345678"},
		{"order ID", "Order ID: 6502530000"},
		{"tracking number", "Tracking # 6502530000"},
		{"degenerate repeated digits", "9999999999"},
		{"ascending sequence", "1234567890"},
		{"descending sequence", "9876543210"},
		{"US fictional 555", "212-555-0199"},
		{"US international fictional 555", "+1 212-555-0199"},
		{"repeated sequence", "1212121212"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if results := ExtractPhoneResults(
				test.input,
				WithDefaultRegion("US"),
				WithMinConfidence(0),
			); len(results) != 0 {
				t.Fatalf("lookalike returned phone results: %#v", results)
			}
		})
	}
}

func TestExtractPhoneResultsStructuredSourcesAndExtensions(t *testing.T) {
	page := `<html lang="en-US"><head>
		<script type="application/ld+json">
			{"@type":"Organization","telephone":"+1 650 253 0000 ext. 42",
			 "contactPoint":{"telephone":"+44 20 7031 3000"}}
		</script>
	</head><body>
		<a href="tel:+1-650-253-0000;ext=42">Call</a>
		<div itemprop="telephone" content="+49 30 12345678"></div>
		<span class="vcard"><span class="tel">+971 50 123 4567</span></span>
	</body></html>`

	results := ExtractPhoneResultsFromHTML(
		page,
		WithMinConfidence(0),
	)
	got := make(map[string]PhoneResult)
	for _, result := range results {
		got[result.E164+"|"+result.Extension] = result
	}
	for _, key := range []string{
		"+16502530000|42",
		"+442070313000|",
		"+493012345678|",
		"+971501234567|",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing structured phone %q in %#v", key, results)
		}
	}
	if result := got["+16502530000|42"]; result.Source != "tel_link" {
		t.Errorf("deduped result source = %q, want tel_link", result.Source)
	}
}

func TestExtractPhoneResultsJSONLDAddressProvidesRegion(t *testing.T) {
	page := `<html><head><script type="application/ld+json">
		{"@type":"Organization","telephone":"030 12345678",
		 "address":{"addressCountry":{"@type":"Country","name":"Germany"}}}
	</script></head><body></body></html>`
	results := ExtractPhoneResultsFromHTML(page, WithMinConfidence(0))
	if len(results) != 1 || results[0].E164 != "+493012345678" {
		t.Fatalf("JSON-LD address region was not applied: %#v", results)
	}
}

func TestExtractPhoneResultsDOMBoundariesAndIgnoredNodes(t *testing.T) {
	page := `<html><body>
		<div>650 253</div><div>0000</div>
		<script>var phone = "+1 650 253 0000";</script>
		<style>.phone { content: "+1 650 253 0000" }</style>
		<noscript>+1 650 253 0000</noscript>
		<a href="https://example.com/?phone=+1-650-253-0000">not phone</a>
		<p>https://example.com/6502530000</p>
		<p>Phone: +1 650 253 0000</p>
	</body></html>`
	results := ExtractPhoneResultsFromHTML(page)
	if len(results) != 1 || results[0].E164 != "+16502530000" {
		t.Fatalf("unexpected DOM extraction: %#v", results)
	}
}

func TestExtractPhoneResultsUnicodeNormalizationAndOffsets(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"Call: ＋１ ٦٥٠ ٢٥٣−٠٠٠٠", "+16502530000"},
		{"Call: +٩١ ९८७६५ ४३२१८", "+919876543218"},
		{"Call: &#43;1&#32;650&#32;253&#32;0000", "+16502530000"},
	}
	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			results := ExtractPhoneResults(test.input)
			if len(results) != 1 || results[0].E164 != test.want {
				t.Fatalf("Unicode/entities were not normalized: %#v", results)
			}
			if results[0].Offset < 0 {
				t.Fatalf("missing source offset: %#v", results[0])
			}
			if !reflect.DeepEqual(results[0].Offsets, []int{results[0].Offset}) {
				t.Fatalf("offset list = %#v", results[0].Offsets)
			}
		})
	}
}

func TestExtractPhoneResultsAmbiguousCountryAndScoring(t *testing.T) {
	results := ExtractPhoneResults(
		"France and Germany offices. Contact: 0612345678",
		WithPageContext("https://example.fr", "fr-FR", http.Header{
			"Content-Language": []string{"fr-FR"},
		}),
		WithMinConfidence(0),
	)
	if len(results) == 0 {
		t.Fatal("expected a valid national-format candidate")
	}
	if !results[0].Ambiguous {
		t.Fatalf("expected ambiguity to be marked, got %#v", results[0])
	}
	if results[0].Region != "FR" {
		t.Fatalf("best region = %s, want FR", results[0].Region)
	}
	if results[0].Confidence <= 0 || results[0].Confidence > 1 {
		t.Fatalf("invalid confidence: %f", results[0].Confidence)
	}

	filtered := ExtractPhoneResults(
		"+1 650 253 0000",
		WithMinConfidence(0.99),
	)
	if len(filtered) != 0 {
		t.Fatalf("high confidence threshold returned %#v", filtered)
	}
}

func TestExtractPhoneResultsDedupeAndPreserveAllTextOffsets(t *testing.T) {
	page := `<html><body>
		<p>Call +1 650 253 0000.</p>
		<p>Again +1 650 253 0000.</p>
		<a href="tel:+1 650 253 0000">Phone</a>
	</body></html>`
	results := ExtractPhoneResultsFromHTML(page)
	if len(results) != 1 {
		t.Fatalf("expected one deduped number, got %#v", results)
	}
	if len(results[0].Offsets) != 2 {
		t.Fatalf("expected both visible-text offsets, got %#v", results[0].Offsets)
	}
	if results[0].Source != "tel_link" {
		t.Fatalf("source = %q, want tel_link", results[0].Source)
	}
}

func TestExtractPhoneResultsFunctionalOptionsAreIsolated(t *testing.T) {
	headers := http.Header{"Content-Language": []string{"de-DE"}}
	option := WithPageContext("https://example.de", "de-DE", headers)
	headers.Set("Content-Language", "ja-JP")
	results := ExtractPhoneResults("Telefon: 030 12345678", option)
	if len(results) == 0 || results[0].Region != "DE" {
		t.Fatalf("page context option was not retained: %#v", results)
	}
}

type phoneGoldenFile struct {
	Expected []string `json:"expected"`
}

func TestPhoneHTMLCorpusGoldenAndPrecisionRecall(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "phones", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	var truePositives, falsePositives, falseNegatives int
	var legacyTruePositives, legacyFalsePositives, legacyFalseNegatives int
	for _, htmlPath := range files {
		t.Run(filepath.Base(htmlPath), func(t *testing.T) {
			page, err := os.ReadFile(htmlPath)
			if err != nil {
				t.Fatal(err)
			}
			goldenPath := strings.TrimSuffix(htmlPath, ".html") + ".json"
			goldenBytes, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatal(err)
			}
			var golden phoneGoldenFile
			if err := json.Unmarshal(goldenBytes, &golden); err != nil {
				t.Fatal(err)
			}
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(page)))
			if err != nil {
				t.Fatal(err)
			}
			pageURL, _ := doc.Find("base[href]").First().Attr("href")
			language, _ := doc.Find("html").First().Attr("lang")
			results := ExtractPhoneResultsFromHTML(
				string(page),
				WithPageContext(pageURL, language, nil),
				WithMinConfidence(0),
			)
			got := make([]string, 0, len(results))
			for _, result := range results {
				got = append(got, result.E164)
			}
			sort.Strings(got)
			want := append([]string(nil), golden.Expected...)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("golden results = %#v, want %#v", got, want)
			}

			expected := stringSet(want)
			newCounts := comparePhoneResults(results, expected)
			truePositives += newCounts[0]
			falsePositives += newCounts[1]
			falseNegatives += newCounts[2]
			legacy := legacyPhoneCandidates(doc)
			legacyCounts := compareLegacyPhoneCandidates(
				legacy,
				expected,
				testRegionFromLanguage(language),
			)
			legacyTruePositives += legacyCounts[0]
			legacyFalsePositives += legacyCounts[1]
			legacyFalseNegatives += legacyCounts[2]
		})
	}
	if len(files) == 0 {
		t.Fatal("no phone HTML corpus files found")
	}
	t.Logf(
		"curated corpus baseline: precision %.2f recall %.2f (TP=%d FP=%d FN=%d)",
		precision(legacyTruePositives, legacyFalsePositives),
		recall(legacyTruePositives, legacyFalseNegatives),
		legacyTruePositives,
		legacyFalsePositives,
		legacyFalseNegatives,
	)
	t.Logf(
		"curated corpus updated: precision %.2f recall %.2f (TP=%d FP=%d FN=%d)",
		precision(truePositives, falsePositives),
		recall(truePositives, falseNegatives),
		truePositives,
		falsePositives,
		falseNegatives,
	)
}

func legacyPhoneCandidates(doc *goquery.Document) []string {
	legacyPattern := regexp.MustCompile(`^\+?[0-9][0-9\s().-]{5,}[0-9]$`)
	var candidates []string
	doc.Find(`a[href^="tel:"]`).Each(func(_ int, selection *goquery.Selection) {
		href, _ := selection.Attr("href")
		value := strings.TrimSpace(href[len("tel:"):])
		if legacyPattern.MatchString(value) {
			candidates = append(candidates, value)
		}
	})
	body := doc.Find("body").First()
	if body.Length() == 0 {
		body = doc.Selection
	}
	for _, field := range strings.FieldsFunc(body.Text(), func(r rune) bool {
		return !(r == '+' || r == '(' || r == ')' || r == '.' || r == '-' ||
			r == ' ' || (r >= '0' && r <= '9'))
	}) {
		field = strings.TrimSpace(field)
		if legacyPattern.MatchString(field) {
			candidates = append(candidates, field)
		}
	}
	return candidates
}

func compareLegacyPhoneCandidates(
	candidates []string,
	expected map[string]struct{},
	region string,
) [3]int {
	matches := make([]PhoneResult, 0, len(candidates))
	for _, candidate := range candidates {
		number, err := phonenumbers.Parse(candidate, region)
		if err != nil || !phonenumbers.IsValidNumber(number) {
			matches = append(matches, PhoneResult{E164: "invalid:" + candidate})
			continue
		}
		matches = append(matches, PhoneResult{
			E164: phonenumbers.Format(number, phonenumbers.E164),
		})
	}
	return comparePhoneResults(matches, expected)
}

func testRegionFromLanguage(language string) string {
	parts := strings.Split(strings.ReplaceAll(language, "_", "-"), "-")
	if len(parts) > 1 {
		return strings.ToUpper(parts[len(parts)-1])
	}
	return "US"
}

func comparePhoneResults(results []PhoneResult, expected map[string]struct{}) [3]int {
	seen := make(map[string]struct{})
	var counts [3]int
	for _, result := range results {
		if _, duplicate := seen[result.E164]; duplicate {
			continue
		}
		seen[result.E164] = struct{}{}
		if _, ok := expected[result.E164]; ok {
			counts[0]++
		} else {
			counts[1]++
		}
	}
	for value := range expected {
		if _, ok := seen[value]; !ok {
			counts[2]++
		}
	}
	return counts
}

func stringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

func precision(truePositive, falsePositive int) float64 {
	if truePositive+falsePositive == 0 {
		return 1
	}
	return float64(truePositive) / float64(truePositive+falsePositive)
}

func recall(truePositive, falseNegative int) float64 {
	if truePositive+falseNegative == 0 {
		return 1
	}
	return float64(truePositive) / float64(truePositive+falseNegative)
}

func BenchmarkExtractPhoneResultsLargePage(b *testing.B) {
	input := strings.Repeat(
		"Contact us at +1 650 253 0000. Order ID: 1234567890. ",
		250,
	)
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ExtractPhoneResults(input, WithDefaultRegion("US"))
	}
}

func BenchmarkExtractPhoneResultsHTMLPage(b *testing.B) {
	var page strings.Builder
	page.WriteString(`<html lang="en-US"><body>`)
	for index := 0; index < 250; index++ {
		page.WriteString(`<p>Contact us at +1 650 253 0000 or reach support.</p>`)
		page.WriteString(`<p>Order ID: 1234567890, version 1.2.345.</p>`)
	}
	page.WriteString(`</body></html>`)
	htmlPage := page.String()
	b.SetBytes(int64(len(htmlPage)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ExtractPhoneResultsFromHTML(htmlPage)
	}
}

func BenchmarkLegacyExtractPhonesLargePage(b *testing.B) {
	legacyPattern := regexp.MustCompile(`^\+?[0-9][0-9\s().-]{5,}[0-9]$`)
	input := strings.Repeat(
		"Contact us at +1 650 253 0000. Order ID: 1234567890. ",
		250,
	)
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for _, field := range strings.FieldsFunc(input, func(r rune) bool {
			return !(r == '+' || r == '(' || r == ')' || r == '.' || r == '-' ||
				r == ' ' || (r >= '0' && r <= '9'))
		}) {
			legacyPattern.MatchString(strings.TrimSpace(field))
		}
	}
}

func FuzzExtractPhoneResults(f *testing.F) {
	for _, seed := range []string{
		"+1 650 253 0000",
		"Call us on +44 20 7031 3000 ext. 42",
		"Order ID: 1234567890",
		"電話 +81 3 1234 5678",
		"&#43;91 98765 43210",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		results := ExtractPhoneResults(input, WithMinConfidence(0))
		for _, result := range results {
			parsed, err := phonenumbers.Parse(result.E164, "ZZ")
			if err != nil || !phonenumbers.IsValidNumber(parsed) {
				t.Fatalf("result %q is not valid E.164: %v", result.E164, err)
			}
		}
	})
}
