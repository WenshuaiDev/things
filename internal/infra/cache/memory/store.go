// Package memory provides a process-local cache for module tests.
package memory

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/WenshuaiDev/things/internal/infra/cache"
	"github.com/WenshuaiDev/things/internal/infra/cache/internal/subscription"
)

type value struct {
	data  []byte
	until time.Time
}

type Store struct {
	mu       sync.Mutex
	values   map[string]value
	leases   map[string]value
	channels map[string]map[*subscription.Feed]struct{}
}

func New() *Store {
	return &Store{values: make(map[string]value), leases: make(map[string]value), channels: make(map[string]map[*subscription.Feed]struct{})}
}

func entry(items map[string]value, key string) (value, bool) {
	v, ok := items[key]
	if ok && !v.until.IsZero() && !time.Now().Before(v.until) {
		delete(items, key)
		return value{}, false
	}
	return v, ok
}

func (s *Store) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := entry(s.values, key)
	return bytes.Clone(v.data), ok, nil
}

func (s *Store) Put(ctx context.Context, key string, data []byte, ttl time.Duration) error {
	if err := cache.CheckKey(ctx, key); err != nil {
		return err
	}
	if err := cache.CheckTTL(ttl, true); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := value{data: bytes.Clone(data)}
	if ttl > 0 {
		v.until = time.Now().Add(ttl)
	}
	s.values[key] = v
	return nil
}

func (s *Store) Expire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return false, err
	}
	if err := cache.CheckTTL(ttl, false); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := entry(s.values, key)
	if ok {
		v.until = time.Now().Add(ttl)
		s.values[key] = v
	}
	return ok, nil
}

func (s *Store) Delete(ctx context.Context, key string) error {
	if err := cache.CheckKey(ctx, key); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func (s *Store) TryLock(ctx context.Context, key string, ttl time.Duration) (cache.Lease, bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return cache.Lease{}, false, err
	}
	if err := cache.CheckTTL(ttl, false); err != nil {
		return cache.Lease{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := entry(s.leases, key); ok {
		return cache.Lease{}, false, nil
	}
	lease := cache.Lease{Key: key, Token: uuid.NewString()}
	s.leases[key] = value{data: []byte(lease.Token), until: time.Now().Add(ttl)}
	return lease, true, nil
}

func (s *Store) Release(ctx context.Context, lease cache.Lease) (bool, error) {
	if err := cache.CheckKey(ctx, lease.Key); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := entry(s.leases, lease.Key)
	if !ok || string(v.data) != lease.Token {
		return false, nil
	}
	delete(s.leases, lease.Key)
	return true, nil
}

func (s *Store) Publish(ctx context.Context, channel string, data []byte) error {
	if err := cache.CheckKey(ctx, channel); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for f := range s.channels[channel] {
		f.Offer(data)
	}
	return nil
}

func (s *Store) Subscribe(ctx context.Context, channel string) (cache.Subscription, error) {
	if err := cache.CheckKey(ctx, channel); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := subscription.New(ctx)
	if s.channels[channel] == nil {
		s.channels[channel] = make(map[*subscription.Feed]struct{})
	}
	s.channels[channel][f] = struct{}{}
	context.AfterFunc(f.Context, func() {
		s.mu.Lock()
		delete(s.channels[channel], f)
		if len(s.channels[channel]) == 0 {
			delete(s.channels, channel)
		}
		s.mu.Unlock()
		f.Finish(nil)
	})
	return f, nil
}
