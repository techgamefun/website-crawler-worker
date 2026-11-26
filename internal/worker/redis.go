package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type redisREST struct {
	url    string
	token  string
	client *http.Client
}

type redisResponse struct {
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

func newRedisREST(url, token string) *redisREST {
	return &redisREST{
		url:   url,
		token: token,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (r *redisREST) execute(ctx context.Context, args ...string) (json.RawMessage, error) {
	body, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("encode Redis command: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create Redis request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+r.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := r.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send Redis command: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil, fmt.Errorf("Redis command returned HTTP %d", response.StatusCode)
	}
	var result redisResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode Redis response: %w", err)
	}
	if result.Error != "" {
		return nil, fmt.Errorf("Redis rejected command: %s", strings.Join(strings.Fields(result.Error), " "))
	}
	return result.Result, nil
}

func (r *redisREST) pop(ctx context.Context, key string) (string, error) {
	result, err := r.execute(ctx, "RPOP", key)
	if err != nil {
		return "", err
	}
	if len(result) == 0 || bytes.Equal(result, []byte("null")) {
		return "", nil
	}
	var id string
	if err := json.Unmarshal(result, &id); err != nil {
		return "", fmt.Errorf("Redis returned a malformed job ID")
	}
	return id, nil
}

func (r *redisREST) push(ctx context.Context, key, jobID string) error {
	_, err := r.execute(ctx, "LPUSH", key, jobID)
	return err
}
