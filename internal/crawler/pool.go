package crawler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"

	"website-crawler-worker/internal/config"
)

type ManagerPool struct {
	available chan *managerSlot
	waiting   chan struct{}
	managers  []*managerSlot
	config    config.Config
	closeOnce sync.Once
	closeErr  error
}

type managerSlot struct {
	manager *Manager
}

func NewManagerPool(cfg config.Config, size int) (*ManagerPool, error) {
	if size < 1 || size > 50 {
		return nil, fmt.Errorf("crawler manager pool size must be between 1 and 50")
	}
	pool := &ManagerPool{
		available: make(chan *managerSlot, size),
		waiting:   make(chan struct{}, size),
		managers:  make([]*managerSlot, 0, size),
		config:    cfg,
	}
	for range size {
		slot := &managerSlot{}
		pool.managers = append(pool.managers, slot)
		pool.available <- slot
	}
	return pool, nil
}

func (p *ManagerPool) Crawl(ctx context.Context, request CrawlRequest) (CrawlResult, error) {
	var slot *managerSlot
	select {
	case slot = <-p.available:
	case <-ctx.Done():
		return CrawlResult{}, ctx.Err()
	case p.waiting <- struct{}{}:
		defer func() { <-p.waiting }()
		select {
		case slot = <-p.available:
		case <-ctx.Done():
			return CrawlResult{}, ctx.Err()
		}
	default:
		return CrawlResult{}, statusError(http.StatusServiceUnavailable, "The crawler and its bounded wait queue are busy.")
	}
	defer func() { p.available <- slot }()
	if slot.manager == nil {
		manager, err := NewManager(p.config)
		if err != nil {
			return CrawlResult{}, err
		}
		slot.manager = manager
	}
	return slot.manager.Crawl(ctx, request)
}

func (p *ManagerPool) Close() error {
	p.closeOnce.Do(func() {
		var closeErrors []error
		for range p.managers {
			slot := <-p.available
			if slot.manager == nil {
				continue
			}
			if err := slot.manager.Close(); err != nil {
				closeErrors = append(closeErrors, err)
			}
		}
		p.closeErr = errors.Join(closeErrors...)
	})
	return p.closeErr
}
