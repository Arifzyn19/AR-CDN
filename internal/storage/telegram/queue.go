package telegram

import (
	"context"
	"fmt"
	"time"

	"github.com/Arifzyn19/AR-CDN/internal/domain"
)

// queue membuat kiriman berjalan satu per satu dengan jeda. Rate limit berlaku
// untuk seluruh channel, jadi semua pengirim ikut menunggu.
type queue struct {
	slot     chan struct{}
	interval time.Duration
	next     time.Time // hanya disentuh pemegang slot
}

func newQueue(interval time.Duration) *queue {
	return &queue{slot: make(chan struct{}, 1), interval: interval}
}

func (q *queue) acquire(ctx context.Context) error {
	select {
	case q.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if wait := time.Until(q.next); wait > 0 && !sleep(ctx, wait) {
		<-q.slot
		return fmt.Errorf("%w: antrean telegram masih harus menunggu %s", domain.ErrStorageUnavailable, wait.Round(time.Second))
	}
	return nil
}

func (q *queue) release(retryAfter time.Duration) {
	q.next = time.Now().Add(max(q.interval, retryAfter))
	<-q.slot
}
