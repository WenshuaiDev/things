package cache_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/cache"
	"github.com/WenshuaiDev/things/internal/infra/cache/memory"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(end) {
			t.Fatal("deadline waiting for cache state")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func value(t *testing.T, s cache.Store, key string, want []byte, found bool) {
	t.Helper()
	got, ok, err := s.Get(t.Context(), key)
	if err != nil || ok != found || !bytes.Equal(got, want) {
		t.Fatalf("Get(%q) = %q,%v,%v; want %q,%v", key, got, ok, err, want, found)
	}
}

func checkCache(t *testing.T, a, b, contender cache.Store) {
	ctx := t.Context()
	t.Run("TTL-and-invalidation", func(t *testing.T) {
		raw := []byte{0, 255, 3}
		must(t, a.Put(ctx, "value", raw, 0))
		raw[0] = 5
		value(t, b, "value", []byte{0, 255, 3}, true)
		ok, err := b.Expire(ctx, "value", 30*time.Millisecond)
		must(t, err)
		if !ok {
			t.Fatal("missing expiring key")
		}
		eventually(t, func() bool {
			_, ok, err := a.Get(ctx, "value")
			must(t, err)
			return !ok
		})
		ok, err = b.Expire(ctx, "value", time.Second)
		if err != nil || ok {
			t.Fatalf("expire missing = %v,%v", ok, err)
		}
		must(t, a.Put(ctx, "replace", nil, 30*time.Millisecond))
		must(t, b.Put(ctx, "replace", []byte{}, 0))
		must(t, a.Put(ctx, "expires", nil, 60*time.Millisecond))
		eventually(t, func() bool {
			_, ok, err := b.Get(ctx, "expires")
			must(t, err)
			return !ok
		})
		value(t, b, "replace", []byte{}, true)
		must(t, b.Delete(ctx, "replace"))
		must(t, a.Delete(ctx, "replace"))
		value(t, b, "replace", nil, false)
		if err := a.Put(ctx, "x", raw, time.Nanosecond); err == nil {
			t.Fatal("fractional millisecond accepted")
		}
		if err := a.Put(ctx, "", raw, 0); err == nil {
			t.Fatal("empty key accepted")
		}
		if _, _, err := a.TryLock(ctx, "lock", 0); err == nil {
			t.Fatal("unbounded lease")
		}
	})
	t.Run("late-release", func(t *testing.T) {
		must(t, a.Put(ctx, "same", []byte("module value"), 0))
		old, ok, err := a.TryLock(ctx, "same", 200*time.Millisecond)
		if err != nil || !ok {
			t.Fatalf("first lease = %v,%v", ok, err)
		}
		if _, ok, err = b.TryLock(ctx, "same", time.Second); err != nil || ok {
			t.Fatalf("busy lease = %v,%v", ok, err)
		}
		var next cache.Lease
		eventually(t, func() bool {
			next, ok, err = b.TryLock(ctx, "same", 5*time.Second)
			must(t, err)
			return ok
		})
		if next.Token == old.Token {
			t.Fatal("reused lease token")
		}
		if ok, err = a.Release(ctx, old); err != nil || ok {
			t.Fatalf("old release = %v,%v", ok, err)
		}
		if _, ok, err = contender.TryLock(ctx, "same", time.Second); err != nil || ok {
			t.Fatalf("stole active lease: %v,%v", ok, err)
		}
		if ok, err = b.Release(ctx, next); err != nil || !ok {
			t.Fatalf("owner release = %v,%v", ok, err)
		}
		if _, ok, err = contender.TryLock(ctx, "same", time.Second); err != nil || !ok {
			t.Fatalf("reacquire = %v,%v", ok, err)
		}
		value(t, b, "same", []byte("module value"), true)
	})
	t.Run("live-subscribers", func(t *testing.T) {
		must(t, a.Publish(ctx, "live", []byte("past")))
		first, err := a.Subscribe(ctx, "live")
		must(t, err)
		defer first.Close()
		second, err := b.Subscribe(ctx, "live")
		must(t, err)
		defer second.Close()
		other, err := a.Subscribe(ctx, "other")
		must(t, err)
		defer other.Close()
		read := func(sub cache.Subscription, want string) {
			t.Helper()
			wait, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			data, err := sub.Next(wait)
			if err != nil || string(data) != want {
				t.Fatalf("notification = %q,%v; want %q", data, err, want)
			}
		}
		must(t, b.Publish(ctx, "live", []byte("now")))
		read(first, "now")
		read(second, "now")
		first.Close()
		if _, err := first.Next(ctx); !errors.Is(err, cache.ErrClosed) {
			t.Fatalf("closed subscription: %v", err)
		}
		must(t, a.Publish(ctx, "live", []byte("next")))
		read(second, "next")
		wait, stop := context.WithTimeout(ctx, 40*time.Millisecond)
		defer stop()
		if _, err := other.Next(wait); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wrong channel: %v", err)
		}
		life, cancel := context.WithCancel(ctx)
		last, err := b.Subscribe(life, "cancel")
		must(t, err)
		cancel()
		if _, err := last.Next(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled subscription: %v", err)
		}
		last.Close()
	})
}

func TestMemoryContract(t *testing.T) {
	s := memory.New()
	checkCache(t, s, s, s)
}

func TestSlowSubscriberGetsRecoverySignal(t *testing.T) {
	s := memory.New()
	sub, err := s.Subscribe(t.Context(), "live")
	must(t, err)
	defer sub.Close()
	for range 128 {
		must(t, s.Publish(t.Context(), "live", []byte("update")))
	}
	if _, err := sub.Next(t.Context()); !errors.Is(err, cache.ErrLagged) {
		t.Fatalf("overflowed subscription = %v", err)
	}
}
