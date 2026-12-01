package main

import (
	"context"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/adapter/inbound/feed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/commercial-usage-metering-service/internal/core/port"
)

// progressObserver is the feed observer plus the ingest_progress writer: the
// api answers UM-I2 503 INGEST_BEHIND from it (LLD §8.7 step 2, B-31).
// Writes are throttled to one per interval and per consumer; a failed write
// is retried at the next poll.
type progressObserver struct {
	feed.Observer
	tx       port.TxRunner
	store    port.IngestProgress
	consumer string
	every    time.Duration
	now      func() time.Time

	mu     sync.Mutex
	last   time.Time
	maxLag time.Duration
}

func (p *progressObserver) Lag(d time.Duration) {
	p.Observer.Lag(d)
	now := p.now()
	p.mu.Lock()
	if d > p.maxLag {
		p.maxLag = d // the worst since the last write
	}
	if now.Sub(p.last) < p.every {
		p.mu.Unlock()
		return
	}
	lag := p.maxLag
	p.last, p.maxLag = now, 0
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.tx.RunInTx(ctx, func(ctx context.Context) error {
		return p.store.RecordProgress(ctx, p.consumer, lag, now)
	}); err != nil {
		p.mu.Lock()
		p.last = time.Time{}
		p.mu.Unlock()
	}
}
