package worker

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type pageDataStorage interface {
	Put(context.Context, string, []byte) error
	Get(context.Context, string) ([]byte, error)
	Delete(context.Context, string) error
}

type b2PageDataStorage struct {
	client *s3.Client
	bucket string
}

type crawlPageProjection struct {
	URL                   string          `json:"url"`
	StatusCode            int             `json:"status_code,omitempty"`
	RenderingMode         string          `json:"rendering_mode,omitempty"`
	Error                 string          `json:"error,omitempty"`
	ClassificationSignals json.RawMessage `json:"classification_signals,omitempty"`
}

func newB2PageDataStorage(ctx context.Context, config Config) (*b2PageDataStorage, error) {
	sdkConfig, err := awsconfig.LoadDefaultConfig(
		ctx,
		awsconfig.WithRegion(config.B2Region),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(config.B2KeyID, config.B2AppKey, ""),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("load B2 S3 client configuration: %w", err)
	}

	client := s3.NewFromConfig(sdkConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(config.B2S3Endpoint)
		options.UsePathStyle = true
	})
	return &b2PageDataStorage{client: client, bucket: config.B2BucketName}, nil
}

func (storage *b2PageDataStorage) Put(
	ctx context.Context,
	key string,
	data []byte,
) error {
	_, err := storage.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:          aws.String(storage.bucket),
		Key:             aws.String(key),
		Body:            bytes.NewReader(data),
		ContentType:     aws.String("application/json"),
		ContentEncoding: aws.String("gzip"),
	})
	if err != nil {
		return fmt.Errorf("put B2 object: %w", err)
	}
	return nil
}

func (storage *b2PageDataStorage) Delete(ctx context.Context, key string) error {
	_, err := storage.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(storage.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete B2 object: %w", err)
	}
	return nil
}

func (storage *b2PageDataStorage) Get(ctx context.Context, key string) ([]byte, error) {
	result, err := storage.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(storage.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("get B2 object: %w", err)
	}
	defer result.Body.Close()
	data, err := io.ReadAll(result.Body)
	if err != nil {
		return nil, fmt.Errorf("read B2 object: %w", err)
	}
	if result.ContentEncoding != nil && *result.ContentEncoding == "gzip" {
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("open compressed B2 object: %w", err)
		}
		defer reader.Close()
		data, err = io.ReadAll(reader)
		if err != nil {
			return nil, fmt.Errorf("decompress B2 object: %w", err)
		}
	}
	return data, nil
}

func compressCrawlPages(data []byte) ([]byte, error) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	if _, err := writer.Write(data); err != nil {
		_ = writer.Close()
		return nil, fmt.Errorf("write compressed crawl pages: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finish compressed crawl pages: %w", err)
	}
	return compressed.Bytes(), nil
}

func encodeCrawlPageProjections(pages []crawlPage) ([]json.RawMessage, error) {
	projections := make([]json.RawMessage, 0, len(pages))
	for _, page := range pages {
		encoded, err := json.Marshal(crawlPageProjection{
			URL:                   page.URL,
			StatusCode:            page.StatusCode,
			RenderingMode:         page.RenderingMode,
			Error:                 page.Error,
			ClassificationSignals: page.ClassificationSignals,
		})
		if err != nil {
			return nil, fmt.Errorf("encode crawler page signals: %w", err)
		}
		projections = append(projections, encoded)
	}
	return projections, nil
}

func newCrawlPageObjectKey(organizationID, crawlID string) (string, error) {
	randomID := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, randomID); err != nil {
		return "", fmt.Errorf("generate object key suffix: %w", err)
	}
	return fmt.Sprintf(
		"website-crawls/%s/%s/%d-%s.json.gz",
		organizationID,
		crawlID,
		time.Now().UTC().UnixNano(),
		hex.EncodeToString(randomID),
	), nil
}
