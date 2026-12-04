package crawler

import (
	"encoding/json"
	"net/url"
	"strings"
)

func ClassifySavedWebsite(request SavedClassificationRequest) SavedClassificationResult {
	typeSignals := typeSignalsFromSaved(request.WebsiteURL, request.Signals, request.BodyText)
	metaText := strings.Join([]string{
		request.Signals.PageTitle,
		request.Signals.MetaDescription,
		request.Signals.OGTitle,
		request.Signals.OGDescription,
		strings.Join(request.Signals.HeadingTexts, " "),
	}, " ")
	bodyText := strings.Join([]string{
		request.BodyText,
		request.Signals.FirstParagraphText,
		strings.Join(request.Signals.BodyClassificationTerms, " "),
	}, " ")

	return SavedClassificationResult{
		SiteType: classifyDetailedSignals(typeSignals).Type,
		WebsiteTopics: classifyTopicText(
			request.WebsiteURL,
			normalizeClassifierText(metaText),
			normalizeClassifierText(bodyText),
		),
	}
}

func ClassifySavedWebsites(requests []SavedClassificationBatchItem) SavedClassificationBatchResponse {
	results := make([]SavedClassificationBatchResult, 0, len(requests))
	for _, request := range requests {
		result := ClassifySavedWebsite(request.SavedClassificationRequest)
		results = append(results, SavedClassificationBatchResult{
			WebsiteID:     request.WebsiteID,
			SiteType:      result.SiteType,
			WebsiteTopics: result.WebsiteTopics,
		})
	}
	return SavedClassificationBatchResponse{Websites: results}
}

func typeSignalsFromSaved(
	rawURL string,
	signals ClassificationSignals,
	bodyText string,
) *typeSignals {
	host, path := "", ""
	if parsed, err := url.Parse(rawURL); err == nil && parsed != nil {
		host = strings.ToLower(parsed.Hostname())
		path = strings.ToLower(parsed.Path)
	}

	titleText := strings.Join([]string{
		signals.PageTitle,
		signals.MetaDescription,
		signals.OGTitle,
		signals.OGDescription,
		strings.Join(signals.HeadingTexts, " "),
		strings.Join(signals.MetaClassificationTerms, " "),
	}, " ")
	fullText := strings.Join([]string{
		bodyText,
		signals.FirstParagraphText,
		strings.Join(signals.BodyClassificationTerms, " "),
	}, " ")
	linkText := strings.Join([]string{
		strings.Join(signals.NavLinkTexts, " "),
		strings.Join(signals.HeaderLinkTexts, " "),
		strings.Join(signals.FooterLinkTexts, " "),
		strings.Join(signals.CTATexts, " "),
	}, " ")
	platformText := strings.Join(signals.JSONLDScripts, " ")
	platformText += " " + signals.Generator

	schemaTypes := make(map[string]struct{})
	for _, schemaType := range append(
		append([]string{}, signals.JSONLDSchemaTypes...),
		signals.MicrodataSchemaTypes...,
	) {
		if key := schemaKey(schemaType); key != "" {
			schemaTypes[key] = struct{}{}
		}
	}
	for _, script := range signals.JSONLDScripts {
		collectDocumentSchemaTypesFromJSON(script, schemaTypes)
	}

	fullText = truncateText(fullText, maxTextChars)
	return &typeSignals{
		rawHost:        host,
		rawPath:        path,
		urlWords:       typePad(host + " " + path),
		titleWords:     typePad(titleText),
		bodyWords:      typePad(fullText),
		fullWords:      typePad(fullText),
		linkWords:      typePad(linkText),
		schemaTypes:    schemaTypes,
		ogType:         strings.ToLower(strings.TrimSpace(signals.OGType)),
		platformText:   strings.ToLower(platformText),
		wordCount:      len(strings.Fields(fullText)),
		internalLinks:  len(signals.NavLinkTexts) + len(signals.HeaderLinkTexts) + len(signals.FooterLinkTexts),
		articles:       signals.ArticleCount,
		passwordInputs: signals.PasswordInputCount,
	}
}

func collectDocumentSchemaTypesFromJSON(raw string, types map[string]struct{}) {
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		collectSchemaTypes(value, types)
	}
}
