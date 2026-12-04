package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Address          string
	ChromeExecutable string
	RequestTimeout   time.Duration
	MaxCrawlDuration time.Duration
	MaxResponseBytes int64
	MaxPages         int
	MaxDepth         int
	MaxQueue         int
	MaxRetries       int
	RetryMaxDelay    time.Duration
	DomainDelay      time.Duration
	RateLimitPerMin  int
	UserAgent        string
}

type LookupEnv func(string) (string, bool)

func Load() (Config, error) {
	return LoadWithLookup(os.LookupEnv)
}

func LoadWithLookup(lookup LookupEnv) (Config, error) {
	defaultAddress := ":8001"
	if port, ok := lookup("PORT"); ok && strings.TrimSpace(port) != "" {
		port = strings.TrimSpace(port)
		if !strings.HasPrefix(port, ":") {
			port = ":" + port
		}
		defaultAddress = port
	}
	cfg := Config{
		Address:          envString(lookup, "HTTP_ADDR", defaultAddress),
		ChromeExecutable: envString(lookup, "CHROME_EXECUTABLE_PATH", ""),
		RequestTimeout:   20 * time.Second,
		MaxCrawlDuration: 80 * time.Second,
		MaxResponseBytes: 1 << 20,
		MaxPages:         6,
		MaxDepth:         2,
		MaxQueue:         256,
		MaxRetries:       2,
		RetryMaxDelay:    5 * time.Second,
		DomainDelay:      time.Second,
		RateLimitPerMin:  30,
		UserAgent:        "BusinessIntelligenceCrawler/1.0",
	}

	var err error
	if cfg.RequestTimeout, err = envDuration(lookup, "CRAWL_REQUEST_TIMEOUT", cfg.RequestTimeout); err != nil {
		return Config{}, err
	}
	if cfg.MaxCrawlDuration, err = envDuration(lookup, "CRAWL_TIMEOUT", cfg.MaxCrawlDuration); err != nil {
		return Config{}, err
	}
	if cfg.MaxResponseBytes, err = envInt64(lookup, "CRAWL_MAX_RESPONSE_BYTES", cfg.MaxResponseBytes); err != nil {
		return Config{}, err
	}
	if cfg.MaxPages, err = envInt(lookup, "CRAWL_MAX_PAGES", cfg.MaxPages); err != nil {
		return Config{}, err
	}
	if cfg.MaxDepth, err = envInt(lookup, "CRAWL_MAX_DEPTH", cfg.MaxDepth); err != nil {
		return Config{}, err
	}
	if cfg.MaxQueue, err = envInt(lookup, "CRAWL_MAX_QUEUE", cfg.MaxQueue); err != nil {
		return Config{}, err
	}
	if cfg.MaxRetries, err = envInt(lookup, "CRAWL_MAX_RETRIES", cfg.MaxRetries); err != nil {
		return Config{}, err
	}
	if cfg.RetryMaxDelay, err = envDuration(lookup, "CRAWL_RETRY_MAX_DELAY", cfg.RetryMaxDelay); err != nil {
		return Config{}, err
	}
	if cfg.DomainDelay, err = envDuration(lookup, "CRAWL_DOMAIN_DELAY", cfg.DomainDelay); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitPerMin, err = envInt(lookup, "CRAWL_RATE_LIMIT_PER_MINUTE", cfg.RateLimitPerMin); err != nil {
		return Config{}, err
	}
	cfg.UserAgent = envString(lookup, "CRAWL_USER_AGENT", cfg.UserAgent)

	switch {
	case cfg.Address == "":
		return Config{}, fmt.Errorf("HTTP_ADDR cannot be empty")
	case cfg.RequestTimeout <= 0:
		return Config{}, fmt.Errorf("CRAWL_REQUEST_TIMEOUT must be positive")
	case cfg.MaxCrawlDuration <= 0 || cfg.MaxCrawlDuration > 10*time.Minute:
		return Config{}, fmt.Errorf("CRAWL_TIMEOUT must be between 1ns and 10m")
	case cfg.MaxResponseBytes <= 0 || cfg.MaxResponseBytes > 10<<20:
		return Config{}, fmt.Errorf("CRAWL_MAX_RESPONSE_BYTES must be between 1 and 10485760")
	case cfg.MaxPages < 1 || cfg.MaxPages > 50:
		return Config{}, fmt.Errorf("CRAWL_MAX_PAGES must be between 1 and 50")
	case cfg.MaxDepth < 0 || cfg.MaxDepth > 10:
		return Config{}, fmt.Errorf("CRAWL_MAX_DEPTH must be between 0 and 10")
	case cfg.MaxQueue < 1 || cfg.MaxQueue > 4096:
		return Config{}, fmt.Errorf("CRAWL_MAX_QUEUE must be between 1 and 4096")
	case cfg.MaxRetries < 0 || cfg.MaxRetries > 5:
		return Config{}, fmt.Errorf("CRAWL_MAX_RETRIES must be between 0 and 5")
	case cfg.RetryMaxDelay < 0:
		return Config{}, fmt.Errorf("CRAWL_RETRY_MAX_DELAY cannot be negative")
	case cfg.DomainDelay < 0:
		return Config{}, fmt.Errorf("CRAWL_DOMAIN_DELAY cannot be negative")
	case cfg.RateLimitPerMin < 1 || cfg.RateLimitPerMin > 600:
		return Config{}, fmt.Errorf("CRAWL_RATE_LIMIT_PER_MINUTE must be between 1 and 600")
	case cfg.UserAgent == "":
		return Config{}, fmt.Errorf("CRAWL_USER_AGENT cannot be empty")
	}

	return cfg, nil
}

func envString(lookup LookupEnv, key, fallback string) string {
	if value, ok := lookup(key); ok {
		return value
	}
	return fallback
}

func envDuration(lookup LookupEnv, key string, fallback time.Duration) (time.Duration, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return duration, nil
}

func envInt(lookup LookupEnv, key string, fallback int) (int, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envInt64(lookup LookupEnv, key string, fallback int64) (int64, error) {
	value, ok := lookup(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}
