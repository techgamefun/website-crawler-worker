package crawler

import (
	"testing"

	"website-crawler-worker/internal/config"
)

func TestManagerPoolDefersManagersUntilCrawl(t *testing.T) {
	cfg, err := config.LoadWithLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	pool, err := NewManagerPool(cfg, 3)
	if err != nil {
		t.Fatal(err)
	}
	for index, slot := range pool.managers {
		if slot.manager != nil {
			t.Fatalf("manager %d was initialized before a crawl", index)
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
