package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func (r *Runner) BackfillCrawlPages(ctx context.Context) error {
	storage, err := newB2PageDataStorage(ctx, r.config)
	if err != nil {
		return err
	}
	database, err := openDatabase(ctx, r.config.DatabaseURL, 2)
	if err != nil {
		return err
	}
	defer database.Close()

	backfilled := 0
	for {
		processed, err := backfillOneCrawl(ctx, database, storage, r.logger)
		if err != nil {
			return err
		}
		if !processed {
			r.logger.Info("B2 crawl data backfill complete", "records", backfilled)
			return nil
		}
		backfilled++
		if backfilled%100 == 0 {
			r.logger.Info("B2 crawl data backfill progress", "records", backfilled)
		}
	}
}

func backfillOneCrawl(
	ctx context.Context,
	database *pgxpool.Pool,
	storage pageDataStorage,
	logger *slog.Logger,
) (bool, error) {
	tx, err := database.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin crawl data backfill: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		crawlID, organizationID, websiteURL string
		homePageURL, homeContent            pgtype.Text
		aboutPageURL, aboutContent          pgtype.Text
		blogPageURL, blogContent            pgtype.Text
		servicePageURL, serviceContent      pgtype.Text
		contactPageURL, contactContent      pgtype.Text
		goalsPageURL, goalsContent          pgtype.Text
		existingObjectKey                   pgtype.Text
		classificationJSON, socialJSON      []byte
	)
	err = tx.QueryRow(ctx, `
		SELECT c.id::text, c.organization_id::text, c.website_url,
			c.home_page_url, c.home_content,
			c.about_page_url, c.about_content, c.blog_page_url, c.blog_content,
			c.service_page_url, c.service_content,
			c.contact_page_url, c.contact_content, c.goals_page_url, c.goals_content,
			c.classification_signals, c.social_links, c.page_data_object_key
		FROM website_crawls c
		WHERE c.page_data_schema_version IS DISTINCT FROM $1
		ORDER BY c.crawled_at, c.id
		LIMIT 1
		FOR UPDATE OF c SKIP LOCKED
	`, crawlDocumentSchemaVersion).Scan(
		&crawlID, &organizationID, &websiteURL,
		&homePageURL, &homeContent,
		&aboutPageURL, &aboutContent, &blogPageURL, &blogContent,
		&servicePageURL, &serviceContent, &contactPageURL, &contactContent,
		&goalsPageURL, &goalsContent, &classificationJSON, &socialJSON,
		&existingObjectKey,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return false, fmt.Errorf("finish crawl data backfill scan: %w", err)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load crawl for B2 backfill: %w", err)
	}

	pages := json.RawMessage(classificationJSON)
	var existingDocument map[string]json.RawMessage
	if existingObjectKey.Valid && existingObjectKey.String != "" {
		legacyJSON, err := storage.Get(ctx, existingObjectKey.String)
		if err != nil {
			return false, fmt.Errorf("load previous B2 crawl object: %w", err)
		}
		if err := json.Unmarshal(legacyJSON, &existingDocument); err == nil {
			if existingPages := existingDocument["pages"]; len(existingPages) > 0 {
				pages = existingPages
			}
		} else {
			var legacyPages []json.RawMessage
			if err := json.Unmarshal(legacyJSON, &legacyPages); err != nil {
				return false, fmt.Errorf("decode previous B2 crawl object: %w", err)
			}
			pages, err = json.Marshal(legacyPages)
			if err != nil {
				return false, fmt.Errorf("encode previous B2 page data: %w", err)
			}
		}
	}
	if len(pages) == 0 {
		pages = json.RawMessage("[]")
	}
	socialLinks, err := decodeStringArray(socialJSON)
	if err != nil {
		return false, fmt.Errorf("decode crawl social links: %w", err)
	}
	document := map[string]any{
		"schema_version":   crawlDocumentSchemaVersion,
		"website_url":      websiteURL,
		"home_page_url":    nullableText(homePageURL),
		"home_content":     nullableText(homeContent),
		"about_page_url":   nullableText(aboutPageURL),
		"about_content":    nullableText(aboutContent),
		"blog_page_url":    nullableText(blogPageURL),
		"blog_content":     nullableText(blogContent),
		"service_page_url": nullableText(servicePageURL),
		"service_content":  nullableText(serviceContent),
		"contact_page_url": nullableText(contactPageURL),
		"contact_content":  nullableText(contactContent),
		"goals_page_url":   nullableText(goalsPageURL),
		"goals_content":    nullableText(goalsContent),
		"social_links":     socialLinks,
		"pages":            json.RawMessage(pages),
	}
	documentJSON, err := json.Marshal(document)
	if err != nil {
		return false, fmt.Errorf("encode backfilled crawl document: %w", err)
	}
	compressed, err := compressCrawlPages(documentJSON)
	if err != nil {
		return false, fmt.Errorf("compress backfilled crawl document: %w", err)
	}
	objectKey, err := newCrawlPageObjectKey(organizationID, crawlID)
	if err != nil {
		return false, fmt.Errorf("create backfill object key: %w", err)
	}

	preserveObject := false
	defer func() {
		if preserveObject {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := storage.Delete(cleanupCtx, objectKey); err != nil {
			logger.Error(
				"could not clean up uncommitted B2 backfill object",
				"object_key", objectKey,
				"error", err,
			)
		}
	}()
	if err := storage.Put(ctx, objectKey, compressed); err != nil {
		return false, fmt.Errorf("upload crawl data to B2: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE website_crawls
		SET page_data_object_key = $2, page_data_schema_version = $3
		WHERE id = $1 AND page_data_schema_version IS DISTINCT FROM $3
	`, crawlID, objectKey, crawlDocumentSchemaVersion); err != nil {
		return false, fmt.Errorf("save B2 backfill reference: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit B2 crawl data backfill: %w", err)
	}
	preserveObject = true
	if existingObjectKey.Valid && existingObjectKey.String != "" {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := storage.Delete(cleanupCtx, existingObjectKey.String); err != nil {
			logger.Error(
				"could not remove superseded legacy B2 crawl object",
				"object_key", existingObjectKey.String,
				"error", err,
			)
		}
		cancel()
	}
	return true, nil
}

func nullableText(value pgtype.Text) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

func decodeStringArray(value []byte) ([]string, error) {
	if len(value) == 0 {
		return []string{}, nil
	}
	var result []string
	if err := json.Unmarshal(value, &result); err != nil {
		return nil, err
	}
	return result, nil
}
