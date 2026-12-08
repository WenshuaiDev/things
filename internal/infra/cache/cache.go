// Package cache defines shared, disposable module state. Durable facts belong in
// PostgreSQL, ClickHouse or the file store. A lease is for repeatable work only.
package cache

import (
	"context"
	"errors"
	"time"
)

var ErrClosed = errors.New("cache subscription closed")
var ErrLagged = errors.New("cache subscriber fell behind; reload current state")

type Lease struct {
	Key   string
	Token string
}

// Next returns one live notification. A subscription is active when Subscribe
// returns. Close or cancellation of the subscription context unblocks Next.
// Offline or slow subscribers can miss changes and must reload current state.
type Subscription interface {
	Next(context.Context) ([]byte, error)
	Close()
}

type Store interface {
	Get(ctx context.Context, key string) (value []byte, found bool, err error)
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Expire(ctx context.Context, key string, ttl time.Duration) (found bool, err error)
	Delete(ctx context.Context, key string) error
	TryLock(ctx context.Context, key string, ttl time.Duration) (Lease, bool, error)
	Release(ctx context.Context, lease Lease) (released bool, err error)
	Publish(ctx context.Context, channel string, value []byte) error
	Subscribe(ctx context.Context, channel string) (Subscription, error)
}

func CheckKey(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("empty cache key or channel")
	}
	return ctx.Err()
}

// A zero TTL on Put stores until explicitly expired, invalidated or evicted.
// Updating a value replaces its previous expiration.
func CheckTTL(ttl time.Duration, allowZero bool) error {
	if ttl < 0 || (!allowZero && ttl == 0) || ttl%time.Millisecond != 0 {
		return errors.New("cache TTL must be whole milliseconds, positive for expiration and locks")
	}
	return nil
}
