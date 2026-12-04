package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"website-crawler-worker/internal/crawler"
)

type crawlResponse struct {
	SchemaVersion  int         `json:"schema_version"`
	WebsiteURL     string      `json:"website_url"`
	SiteType       *string     `json:"site_type,omitempty"`
	WebsiteTopics  []string    `json:"website_topics,omitempty"`
	Language       *string     `json:"language,omitempty"`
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
	Emails         []string    `json:"emails,omitempty"`
	SocialLinks    []string    `json:"social_links"`
	Phones         []string    `json:"phones,omitempty"`
	Pages          []crawlPage `json:"pages"`
}

const crawlDocumentSchemaVersion = 3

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

func (e *retryableCrawlError) Error() string {
	return e.detail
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
	if r.crawlerPool == nil {
		return fmt.Errorf("embedded crawler manager pool is not initialized")
	}
	result, err := r.crawlerPool.Crawl(ctx, crawler.CrawlRequest{
		WebsiteURL: current.websiteURL,
		MaxPages:   &maxPages,
		MaxDepth:   &maxDepth,
	})
	if err != nil {
		return mapCrawlFailure(err)
	}
	crawlResult, err := crawlResponseFromResult(result)
	if err != nil {
		return fmt.Errorf("map embedded crawler result: %w", err)
	}
	return r.persistCrawl(ctx, jobID, current, crawlResult)
}

func mapCrawlFailure(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &retryableCrawlError{detail: err.Error()}
	}
	var crawlError *crawler.CrawlError
	if errors.As(err, &crawlError) {
		switch crawlError.FailureCode() {
		case "dns_resolution", "connection_refused", "timeout", "blocked":
			return &retryableCrawlError{detail: crawlError.Error()}
		}
	}
	return err
}

func crawlResponseFromResult(result crawler.CrawlResult) (crawlResponse, error) {
	encoded, err := json.Marshal(result)
	if err != nil {
		return crawlResponse{}, err
	}
	var response crawlResponse
	if err := json.Unmarshal(encoded, &response); err != nil {
		return crawlResponse{}, err
	}
	return response, nil
}

func crawlDocumentForStorage(result crawlResponse) crawlResponse {
	result.SchemaVersion = crawlDocumentSchemaVersion
	result.SiteType = nil
	result.WebsiteTopics = nil
	result.Language = nil
	result.Emails = nil
	result.Phones = nil
	return result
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
	topics := result.WebsiteTopics
	if topics == nil {
		topics = []string{}
	}
	topicsJSON, err := marshalJSONText(topics)
	if err != nil {
		return fmt.Errorf("encode website topics: %w", err)
	}
	crawlJSON, err := json.Marshal(crawlDocumentForStorage(result))
	if err != nil {
		return fmt.Errorf("encode crawl document: %w", err)
	}
	compressedPages, err := compressCrawlPages(crawlJSON)
	if err != nil {
		return fmt.Errorf("compress full crawl pages: %w", err)
	}
	if r.pageDataStorage == nil {
		return fmt.Errorf("B2 crawl page storage is not initialized")
	}

	tx, err := r.database.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin crawl persistence: %w", err)
	}
	defer tx.Rollback(ctx)
	var previousPageDataKey pgtype.Text
	err = tx.QueryRow(ctx, `
		SELECT page_data_object_key
		FROM website_crawls
		WHERE organization_id = $1 AND website_url = $2
		FOR UPDATE
	`, current.organizationID, result.WebsiteURL).Scan(&previousPageDataKey)
	if err != nil && err != pgx.ErrNoRows {
		return fmt.Errorf("load previous crawl page object: %w", err)
	}
	var crawlID string
	err = tx.QueryRow(ctx, `
		INSERT INTO website_crawls (
			id, organization_id, created_by_user_id, website_url, source, crawled_at
		) VALUES (
			gen_random_uuid(), $1, $2, $3, 'crawler', now()
		)
		ON CONFLICT (organization_id, website_url) DO UPDATE SET
			created_by_user_id = EXCLUDED.created_by_user_id,
			source = 'crawler', crawled_at = now()
		RETURNING id::text
	`, current.organizationID, current.userID, result.WebsiteURL).Scan(&crawlID)
	if err != nil {
		return fmt.Errorf("save website crawl: %w", err)
	}
	objectKey, err := newCrawlPageObjectKey(current.organizationID, crawlID)
	if err != nil {
		return fmt.Errorf("create crawl page object key: %w", err)
	}
	preserveObject := false
	defer func() {
		if preserveObject {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := r.pageDataStorage.Delete(cleanupCtx, objectKey); err != nil {
			r.logger.Error(
				"could not clean up uncommitted B2 crawl object",
				"object_key", objectKey,
				"error", err,
			)
		}
	}()
	if err := r.pageDataStorage.Put(ctx, objectKey, compressedPages); err != nil {
		return fmt.Errorf("upload crawl pages to B2: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawls
		SET page_data_object_key = $2, page_data_schema_version = $3
		WHERE id = $1
	`, crawlID, objectKey, crawlDocumentSchemaVersion); err != nil {
		return fmt.Errorf("save B2 crawl object reference: %w", err)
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
	if err := importCrawlContacts(
		ctx,
		tx,
		current,
		websiteID,
		result.Emails,
		result.Phones,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawl_jobs
		SET status = 'succeeded', crawl_id = $2, error = NULL,
			updated_at = now(), completed_at = now()
		WHERE id = $1
	`, jobID, crawlID); err != nil {
		return fmt.Errorf("mark crawl job successful: %w", err)
	}
	followups, err := r.insertFollowupJobs(
		ctx,
		tx,
		current,
		websiteID,
		canonicalURL,
		crawlID,
	)
	if err != nil {
		return err
	}
	preserveObject = true
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit crawl result: %w", err)
	}
	if previousPageDataKey.Valid && previousPageDataKey.String != "" &&
		previousPageDataKey.String != objectKey {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := r.pageDataStorage.Delete(cleanupCtx, previousPageDataKey.String); err != nil {
			r.logger.Error(
				"could not remove superseded B2 crawl object",
				"object_key", previousPageDataKey.String,
				"error", err,
			)
		}
		cancel()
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

func (r *Runner) insertFollowupJobs(
	ctx context.Context,
	tx pgx.Tx,
	current claimedJob,
	websiteID,
	websiteURL,
	crawlID string,
) ([]job, error) {
	var followups []job
	for _, strategy := range []string{"mobile", "desktop"} {
		var jobID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO pagespeed_scan_jobs (
				id, organization_id, created_by_user_id, website_id,
				website_url, strategy, status, attempts, created_at, updated_at
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, 'queued', 0, now(), now())
			RETURNING id::text
		`, current.organizationID, current.userID, websiteID, websiteURL, strategy).Scan(&jobID); err != nil {
			return nil, fmt.Errorf("queue PageSpeed %s scan: %w", strategy, err)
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

func importCrawlContacts(
	ctx context.Context,
	tx pgx.Tx,
	current claimedJob,
	websiteID string,
	emails []string,
	phones []string,
) error {
	rows, err := tx.Query(ctx, `
		SELECT business_email, business_phone FROM contacts
		WHERE website_id = $1 AND organization_id = $2
	`, websiteID, current.organizationID)
	if err != nil {
		return fmt.Errorf("load existing website contacts: %w", err)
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
				id, organization_id, created_by_user_id, website_id,
				business_email, is_publicly_listed
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, true)
		`, current.organizationID, current.userID, websiteID, normalized); err != nil {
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
				id, organization_id, created_by_user_id, website_id,
				business_phone, is_publicly_listed
			) VALUES (gen_random_uuid(), $1, $2, $3, $4, true)
		`, current.organizationID, current.userID, websiteID, normalized); err != nil {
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
