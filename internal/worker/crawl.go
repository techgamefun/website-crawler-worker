package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type crawlResponse struct {
	WebsiteURL     string      `json:"website_url"`
	SiteType       *string     `json:"site_type"`
	WebsiteTopics  []string    `json:"website_topics"`
	Language       *string     `json:"language"`
	HomePageURL    *string     `json:"home_page_url"`
	HomeContent    *string     `json:"home_content"`
	AboutPageURL   *string     `json:"about_page_url"`
	AboutContent   *string     `json:"about_content"`
	BlogPageURL    *string     `json:"blog_page_url"`
	BlogContent    *string     `json:"blog_content"`
	ServicePageURL *string     `json:"service_page_url"`
	ServiceContent *string     `json:"service_content"`
	ContactPageURL *string     `json:"contact_page_url"`
	ContactContent *string     `json:"contact_content"`
	GoalsPageURL   *string     `json:"goals_page_url"`
	GoalsContent   *string     `json:"goals_content"`
	Emails         []string    `json:"emails"`
	SocialLinks    []string    `json:"social_links"`
	Phones         []string    `json:"phones"`
	Pages          []crawlPage `json:"pages"`
}

type crawlPage struct {
	URL                   string            `json:"url"`
	StatusCode            int               `json:"status_code,omitempty"`
	RenderingMode         string            `json:"rendering_mode,omitempty"`
	Error                 string            `json:"error,omitempty"`
	Title                 string            `json:"title"`
	MetaDescription       string            `json:"meta_description"`
	Language              string            `json:"language,omitempty"`
	Headings              []string          `json:"headings"`
	CanonicalURL          string            `json:"canonical_url,omitempty"`
	Text                  string            `json:"text"`
	Links                 []any             `json:"links"`
	Selected              map[string]string `json:"selected,omitempty"`
	ClassificationSignals json.RawMessage   `json:"classification_signals,omitempty"`
}

func marshalJSONText(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

type retryableCrawlError struct {
	detail string
}

var crawlerServiceRetryDelays = [...]time.Duration{
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

func (e *retryableCrawlError) Error() string {
	return e.detail
}

func (r *Runner) postCrawlerServiceWithRetry(
	ctx context.Context,
	path string,
	body []byte,
) (*http.Response, error) {
	endpoint := r.NextCrawlerServiceURL() + path
	return PostCrawlerRequestWithRetry(ctx, r.httpClient, endpoint, body, waitForCrawlerRetry)
}

// PostCrawlerRequestWithRetry posts a JSON request and retries transient failures.
func PostCrawlerRequestWithRetry(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	body []byte,
	wait func(context.Context, time.Duration) error,
) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		request, err := newJSONRequest(ctx, http.MethodPost, endpoint, body)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt >= len(crawlerServiceRetryDelays) {
				return nil, fmt.Errorf("crawler service request failed after %d attempts: %w", attempt+1, err)
			}
		} else {
			if !retryableCrawlerStatus(response.StatusCode) || attempt >= len(crawlerServiceRetryDelays) {
				return response, nil
			}
			if response.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
				_ = response.Body.Close()
			}
		}

		if err := wait(ctx, crawlerServiceRetryDelays[attempt]); err != nil {
			return nil, err
		}
	}
}

func retryableCrawlerStatus(statusCode int) bool {
	return statusCode == http.StatusBadGateway ||
		statusCode == http.StatusServiceUnavailable ||
		statusCode == http.StatusGatewayTimeout
}

func waitForCrawlerRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) processCrawl(ctx context.Context, jobID string, current claimedJob) error {
	excluded, err := isExcludedDomain(ctx, r.database, current.organizationID, current.websiteURL)
	if err != nil {
		return err
	}
	if excluded {
		if _, err := r.database.Exec(ctx, `
			DELETE FROM website_crawl_jobs WHERE id = $1 AND status = 'running'
		`, jobID); err != nil {
			return fmt.Errorf("delete excluded crawl job: %w", err)
		}
		return nil
	}
	var maxPages, maxDepth int
	err = r.database.QueryRow(ctx, `
		SELECT crawl_max_pages, crawl_max_depth FROM application_settings
		WHERE organization_id = $1
	`, current.organizationID).Scan(&maxPages, &maxDepth)
	if err == pgx.ErrNoRows {
		maxPages, maxDepth = 6, 2
	} else if err != nil {
		return fmt.Errorf("load crawl settings: %w", err)
	}
	requestBody, err := json.Marshal(map[string]any{
		"website_url": current.websiteURL,
		"max_pages":   maxPages,
		"max_depth":   maxDepth,
	})
	if err != nil {
		return fmt.Errorf("encode crawler request: %w", err)
	}
	if err := r.WarmCrawlerServices(ctx); err != nil {
		return err
	}
	response, err := r.postCrawlerServiceWithRetry(ctx, "/crawl", requestBody)
	if err != nil {
		return fmt.Errorf("crawler service request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		var detail struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(body, &detail)
		if detail.Detail == "" {
			detail.Detail = fmt.Sprintf("Crawler service returned HTTP %d.", response.StatusCode)
		}
		var code string
		_ = json.Unmarshal(body, &struct {
			Code *string `json:"code"`
		}{Code: &code})
		if code == "dns_resolution" || code == "connection_refused" || code == "timeout" || code == "blocked" {
			return &retryableCrawlError{detail: detail.Detail}
		}
		return fmt.Errorf("%s", detail.Detail)
	}

	var result crawlResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&result); err != nil {
		return fmt.Errorf("decode crawler response: %w", err)
	}
	return r.persistCrawl(ctx, jobID, current, result)
}

func isExcludedDomain(ctx context.Context, db *pgxpool.Pool, organizationID, websiteURL string) (bool, error) {
	_, domain, err := NormalizeWebsiteURL(websiteURL)
	if err != nil {
		return false, err
	}
	labels := strings.Split(domain, ".")
	candidates := make([]string, 0, len(labels))
	for index := 0; index < len(labels)-1; index++ {
		candidates = append(candidates, strings.Join(labels[index:], "."))
	}
	var exists bool
	err = db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM excluded_domains
			WHERE organization_id = $1 AND domain = ANY($2::text[])
		)
	`, organizationID, candidates).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check excluded domain: %w", err)
	}
	return exists, nil
}

func (r *Runner) persistCrawl(ctx context.Context, jobID string, current claimedJob, result crawlResponse) error {
	canonicalURL, domain, err := NormalizeWebsiteURL(result.WebsiteURL)
	if err != nil {
		return fmt.Errorf("crawler returned invalid website URL: %w", err)
	}
	signals := make([]json.RawMessage, 0, len(result.Pages))
	for _, page := range result.Pages {
		encoded, err := json.Marshal(page)
		if err != nil {
			return fmt.Errorf("encode crawler page signals: %w", err)
		}
		signals = append(signals, encoded)
	}
	signalsJSON, err := marshalJSONText(signals)
	if err != nil {
		return fmt.Errorf("encode crawl signals: %w", err)
	}
	topics := result.WebsiteTopics
	if topics == nil {
		topics = []string{}
	}
	topicsJSON, err := marshalJSONText(topics)
	if err != nil {
		return fmt.Errorf("encode website topics: %w", err)
	}
	emailsJSON, err := marshalJSONText(result.Emails)
	if err != nil {
		return fmt.Errorf("encode crawl emails: %w", err)
	}
	phonesJSON, err := marshalJSONText(result.Phones)
	if err != nil {
		return fmt.Errorf("encode crawl phones: %w", err)
	}
	socialJSON, err := marshalJSONText(result.SocialLinks)
	if err != nil {
		return fmt.Errorf("encode crawl social links: %w", err)
	}

	tx, err := r.database.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin crawl persistence: %w", err)
	}
	defer tx.Rollback(ctx)
	var crawlID string
	err = tx.QueryRow(ctx, `
		INSERT INTO website_crawls (
			id, organization_id, created_by_user_id, website_url, site_type,
			home_page_url, home_content, about_page_url, about_content,
			blog_page_url, blog_content, service_page_url, service_content,
			contact_page_url, contact_content, goals_page_url, goals_content,
			classification_signals, emails, phones, social_links, source, crawled_at
		) VALUES (
			gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16, $17, $18, $19, $20, 'crawler', now()
		)
		ON CONFLICT (organization_id, website_url) DO UPDATE SET
			created_by_user_id = EXCLUDED.created_by_user_id,
			site_type = COALESCE(EXCLUDED.site_type, website_crawls.site_type),
			home_page_url = EXCLUDED.home_page_url, home_content = EXCLUDED.home_content,
			about_page_url = EXCLUDED.about_page_url, about_content = EXCLUDED.about_content,
			blog_page_url = EXCLUDED.blog_page_url, blog_content = EXCLUDED.blog_content,
			service_page_url = EXCLUDED.service_page_url, service_content = EXCLUDED.service_content,
			contact_page_url = EXCLUDED.contact_page_url, contact_content = EXCLUDED.contact_content,
			goals_page_url = EXCLUDED.goals_page_url, goals_content = EXCLUDED.goals_content,
			classification_signals = EXCLUDED.classification_signals,
			emails = EXCLUDED.emails, phones = EXCLUDED.phones,
			social_links = EXCLUDED.social_links, source = 'crawler', crawled_at = now()
		RETURNING id::text
	`, current.organizationID, current.userID, result.WebsiteURL, result.SiteType,
		result.HomePageURL, result.HomeContent, result.AboutPageURL, result.AboutContent,
		result.BlogPageURL, result.BlogContent, result.ServicePageURL, result.ServiceContent,
		result.ContactPageURL, result.ContactContent, result.GoalsPageURL, result.GoalsContent,
		signalsJSON, emailsJSON, phonesJSON, socialJSON,
	).Scan(&crawlID)
	if err != nil {
		return fmt.Errorf("save website crawl: %w", err)
	}
	var websiteID string
	category := result.SiteType
	pageType := pageTypeForCategory(category)
	favicon := "https://www.google.com/s2/favicons?domain_url=" + url.QueryEscape(canonicalURL) + "&sz=64"
	err = tx.QueryRow(ctx, `
		INSERT INTO websites (
			id, organization_id, created_by_user_id, website_url, domain,
			favicon_url, crawl_id, category, page_type, site_topic, language,
			status, discovery_source, updated_at
		) VALUES (
			gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
			'new', 'manual', now()
		)
		ON CONFLICT (organization_id, domain) DO UPDATE SET
			website_url = EXCLUDED.website_url, crawl_id = EXCLUDED.crawl_id,
			category = COALESCE(EXCLUDED.category, websites.category),
			page_type = CASE WHEN websites.classification_manual THEN websites.page_type
				ELSE COALESCE(EXCLUDED.page_type, websites.page_type) END,
			language = COALESCE(websites.language, EXCLUDED.language),
			site_topic = CASE WHEN websites.site_topic::text = '[]'
				THEN EXCLUDED.site_topic ELSE websites.site_topic END,
			updated_at = now()
		RETURNING id::text
	`, current.organizationID, current.userID, canonicalURL, domain, favicon,
		crawlID, category, pageType, topicsJSON, result.Language,
	).Scan(&websiteID)
	if err != nil {
		return fmt.Errorf("save website registry record: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawl_jobs
		SET status = 'succeeded', crawl_id = $2, error = NULL,
			updated_at = now(), completed_at = now()
		WHERE id = $1
	`, jobID, crawlID); err != nil {
		return fmt.Errorf("mark crawl job successful: %w", err)
	}
	followups, err := r.insertFollowupJobs(ctx, tx, current, websiteID, canonicalURL, domain, crawlID)
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit crawl result: %w", err)
	}
	for _, followup := range followups {
		if err := r.redis.push(ctx, followup.queue.key, followup.id); err != nil {
			r.logger.Error(
				"follow-up job remains available for database recovery",
				"type", followup.queue.jobType,
				"id", followup.id,
				"error", err,
			)
		}
	}
	return nil
}

func (r *Runner) insertFollowupJobs(ctx context.Context, tx pgx.Tx, current claimedJob, websiteID, websiteURL, domain, crawlID string) ([]job, error) {
	var followups []job
	var companyID *string
	err := tx.QueryRow(ctx, `SELECT id::text FROM companies WHERE organization_id = $1 AND domain = $2 LIMIT 1`,
		current.organizationID, domain,
	).Scan(&companyID)
	if err == pgx.ErrNoRows {
		companyID = nil
	} else if err != nil {
		return nil, fmt.Errorf("find matching company: %w", err)
	}
	if companyID != nil {
		if err := importCrawlContacts(ctx, tx, current, *companyID, crawlID); err != nil {
			return nil, err
		}
	}
	for _, strategy := range []string{"mobile", "desktop"} {
		var jobID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO pagespeed_scan_jobs (
				id, organization_id, created_by_user_id, company_id, website_id,
				website_url, strategy, status, attempts, created_at, updated_at
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, 'queued', 0, now(), now())
			RETURNING id::text
		`, current.organizationID, current.userID, companyID, websiteID, websiteURL, strategy).Scan(&jobID); err != nil {
			return nil, fmt.Errorf("queue PageSpeed %s scan: %w", strategy, err)
		}

		if companyID != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO pagespeed_scan_job_companies (job_id, company_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, jobID, *companyID); err != nil {
				return nil, fmt.Errorf("link PageSpeed scan to company: %w", err)
			}
		}
		followups = append(followups, job{queue: queue{jobType: "pagespeed", key: "pagespeed-scan:jobs"}, id: jobID})
	}
	var crawledAt time.Time
	if err := tx.QueryRow(ctx, `SELECT crawled_at FROM website_crawls WHERE id = $1`, crawlID).Scan(&crawledAt); err != nil {
		return nil, fmt.Errorf("read crawl timestamp: %w", err)
	}
	for _, spec := range []struct {
		table string
		key   string
	}{{"website_corpus_analysis_jobs", "website-corpus-analysis:jobs"}, {"website_ahrefs_domain_rating_jobs", "website-ahrefs-domain-rating:jobs"}} {
		var jobID string
		if err := tx.QueryRow(ctx, fmt.Sprintf(`
			INSERT INTO %s (id, organization_id, created_by_user_id, website_id,
				source_crawled_at, status, attempts, created_at, updated_at)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, 'queued', 0, now(), now())
			ON CONFLICT (website_id, source_crawled_at) DO NOTHING
			RETURNING id::text
		`, spec.table), current.organizationID, current.userID, websiteID, crawledAt).Scan(&jobID); err == nil {
			queueType := "keywords"
			if spec.table == "website_ahrefs_domain_rating_jobs" {
				queueType = "ahrefs"
			}
			followups = append(followups, job{queue: queue{jobType: queueType, key: spec.key}, id: jobID})
		} else if err != pgx.ErrNoRows {
			return nil, fmt.Errorf("queue %s follow-up: %w", spec.table, err)
		}
	}
	return followups, nil
}

func importCrawlContacts(ctx context.Context, tx pgx.Tx, current claimedJob, companyID, crawlID string) error {
	var emailsJSON, phonesJSON []byte
	if err := tx.QueryRow(ctx, `
		SELECT emails, phones FROM website_crawls
		WHERE id = $1 AND organization_id = $2
	`, crawlID, current.organizationID).Scan(&emailsJSON, &phonesJSON); err != nil {
		return fmt.Errorf("load extracted crawl contacts: %w", err)
	}
	var emails, phones []string
	if err := json.Unmarshal(emailsJSON, &emails); err != nil {
		return fmt.Errorf("decode extracted emails: %w", err)
	}
	if err := json.Unmarshal(phonesJSON, &phones); err != nil {
		return fmt.Errorf("decode extracted phones: %w", err)
	}
	rows, err := tx.Query(ctx, `
		SELECT business_email, business_phone FROM contacts
		WHERE company_id = $1
	`, companyID)
	if err != nil {
		return fmt.Errorf("load existing company contacts: %w", err)
	}
	emailSet, phoneSet := map[string]struct{}{}, map[string]struct{}{}
	for rows.Next() {
		var email, phone *string
		if err := rows.Scan(&email, &phone); err != nil {
			rows.Close()
			return fmt.Errorf("read existing company contact: %w", err)
		}
		if email != nil {
			emailSet[strings.ToLower(strings.TrimSpace(*email))] = struct{}{}
		}
		if phone != nil {
			phoneSet[phoneKey(*phone)] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate existing company contacts: %w", err)
	}
	rows.Close()
	for _, email := range emails {
		normalized := strings.ToLower(strings.TrimSpace(email))
		if normalized == "" {
			continue
		}
		if _, exists := emailSet[normalized]; exists {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO contacts (
				id, organization_id, created_by_user_id, company_id,
				business_email, is_publicly_listed
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, true)
		`, current.organizationID, current.userID, companyID, normalized); err != nil {
			return fmt.Errorf("import crawled email contact: %w", err)
		}
		emailSet[normalized] = struct{}{}
	}
	for _, phone := range phones {
		normalized := strings.TrimSpace(phone)
		key := phoneKey(normalized)
		if normalized == "" || key == "" {
			continue
		}
		if _, exists := phoneSet[key]; exists {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO contacts (
				id, organization_id, created_by_user_id, company_id,
				business_phone, is_publicly_listed
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, true)
		`, current.organizationID, current.userID, companyID, normalized); err != nil {
			return fmt.Errorf("import crawled phone contact: %w", err)
		}
		phoneSet[key] = struct{}{}
	}
	return nil
}

func phoneKey(value string) string {
	var digits strings.Builder
	for _, character := range value {
		if character >= '0' && character <= '9' {
			digits.WriteRune(character)
		}
	}
	return digits.String()
}

func newJSONRequest(ctx context.Context, method, endpoint string, body []byte) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create JSON request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	return request, nil
}

func pageTypeForCategory(category *string) *string {
	if category == nil {
		return nil
	}
	pageTypes := map[string]string{
		"directories_listings": "business_listing", "marketplace": "business_listing",
		"classifieds": "business_listing", "job_boards_career_portals": "business_listing",
		"real_estate_property_portals": "business_listing", "news_editorial": "news",
		"blog": "blog", "ecommerce_retail": "ecommerce", "deals_and_coupons": "ecommerce",
		"documentation_knowledge_base": "documentation", "api_and_developer_platform": "documentation",
		"help_centers_support_portals": "documentation", "wiki_and_encyclopedia": "documentation",
		"forums_communities": "forum", "question_and_answer": "forum",
		"media_video_podcast_hubs": "media", "video_platform": "media",
		"audio_and_podcast_platform": "media", "photo_and_image_gallery": "media",
		"saas_corporate_marketing": "business_site", "corporate_and_business_website": "business_site",
		"portfolio_and_personal_website": "business_site", "landing_page_and_lead_generation": "business_site",
	}
	value, ok := pageTypes[*category]
	if !ok {
		return nil
	}
	return &value
}

// NormalizeWebsiteURL returns a canonical HTTPS URL and its normalized domain.
func NormalizeWebsiteURL(value string) (string, string, error) {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", "", fmt.Errorf("website URL is invalid")
	}
	domain := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	domain = strings.TrimPrefix(domain, "www.")
	if domain == "" {
		return "", "", fmt.Errorf("website URL has no domain")
	}
	return "https://" + domain + "/", domain, nil
}
