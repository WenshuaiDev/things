// Package valkey implements the cache contract on a shared Valkey 9 server.
package valkey

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	vk "github.com/valkey-io/valkey-go"

	"github.com/WenshuaiDev/things/internal/infra/cache"
	"github.com/WenshuaiDev/things/internal/infra/cache/internal/subscription"
)

type Store struct {
	client vk.Client
	prefix string
	life   context.Context
	stop   context.CancelFunc
}

// The namespace isolates values, leases and notifications across installations.
// endpoint accepts valkey:// and valkeys:// URLs, including ACL credentials.
func Open(endpoint, namespace string) (*Store, error) {
	if namespace == "" || strings.Contains(namespace, ":") {
		return nil, errors.New("cache namespace must be nonempty and contain no colon")
	}
	opts, err := Options(endpoint)
	if err != nil {
		return nil, err
	}
	client, err := vk.NewClient(opts)
	if err != nil {
		return nil, err
	}
	life, stop := context.WithCancel(context.Background())
	return &Store{client: client, prefix: namespace + ":", life: life, stop: stop}, nil
}

func Options(endpoint string) (vk.ClientOption, error) {
	address, err := url.Parse(endpoint)
	if err != nil || address.Hostname() == "" || (address.Scheme != "valkey" && address.Scheme != "valkeys") {
		return vk.ClientOption{}, errors.New("expected a Valkey endpoint")
	}
	opts, err := vk.ParseURL(endpoint)
	if err != nil {
		return vk.ClientOption{}, errors.New("invalid Valkey connection configuration")
	}
	opts.DisableCache = true
	opts.DisableRetry = true
	opts.ForceSingleClient = true
	return opts, nil
}

// Ping includes the authenticated handshake in the same deadline as the command.
func Ping(ctx context.Context, opts vk.ClientOption) error {
	opts.DialCtxFn = func(_ context.Context, addr string, dialer *net.Dialer, secure *tls.Config) (net.Conn, error) {
		var c net.Conn
		var err error
		if secure != nil {
			c, err = (&tls.Dialer{NetDialer: dialer, Config: secure}).DialContext(ctx, "tcp", addr)
		} else {
			c, err = dialer.DialContext(ctx, "tcp", addr)
		}
		if err == nil {
			context.AfterFunc(ctx, func() { _ = c.Close() })
		}
		return c, err
	}
	client, err := vk.NewClient(opts)
	if err != nil {
		return errors.New("Valkey authentication or connection unavailable")
	}
	defer client.Close()
	if err := client.Do(ctx, client.B().Ping().Build()).Error(); err != nil {
		return errors.New("Valkey PING failed")
	}
	return nil
}

func (s *Store) Close() {
	s.stop()
	s.client.Close()
}

func (s *Store) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return nil, false, err
	}
	value, err := s.client.Do(ctx, s.client.B().Get().Key(s.prefix+"v:"+key).Build()).ToString()
	if vk.IsValkeyNil(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return []byte(value), true, nil
}

func (s *Store) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if err := cache.CheckKey(ctx, key); err != nil {
		return err
	}
	if err := cache.CheckTTL(ttl, true); err != nil {
		return err
	}
	cmd := s.client.B().Set().Key(s.prefix + "v:" + key).Value(string(value))
	if ttl == 0 {
		return s.client.Do(ctx, cmd.Build()).Error()
	}
	return s.client.Do(ctx, cmd.PxMilliseconds(ttl.Milliseconds()).Build()).Error()
}

func (s *Store) Expire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return false, err
	}
	if err := cache.CheckTTL(ttl, false); err != nil {
		return false, err
	}
	n, err := s.client.Do(ctx, s.client.B().Pexpire().Key(s.prefix+"v:"+key).Milliseconds(ttl.Milliseconds()).Build()).AsInt64()
	return n == 1, err
}

func (s *Store) Delete(ctx context.Context, key string) error {
	if err := cache.CheckKey(ctx, key); err != nil {
		return err
	}
	return s.client.Do(ctx, s.client.B().Del().Key(s.prefix+"v:"+key).Build()).Error()
}

func (s *Store) TryLock(ctx context.Context, key string, ttl time.Duration) (cache.Lease, bool, error) {
	if err := cache.CheckKey(ctx, key); err != nil {
		return cache.Lease{}, false, err
	}
	if err := cache.CheckTTL(ttl, false); err != nil {
		return cache.Lease{}, false, err
	}
	lease := cache.Lease{Key: key, Token: uuid.NewString()}
	err := s.client.Do(ctx, s.client.B().Set().Key(s.prefix+"l:"+key).Value(lease.Token).Nx().PxMilliseconds(ttl.Milliseconds()).Build()).Error()
	if vk.IsValkeyNil(err) {
		return cache.Lease{}, false, nil
	}
	if err != nil {
		return cache.Lease{}, false, err
	}
	return lease, true, nil
}

func (s *Store) Release(ctx context.Context, lease cache.Lease) (bool, error) {
	if err := cache.CheckKey(ctx, lease.Key); err != nil {
		return false, err
	}
	n, err := s.client.Do(ctx, s.client.B().Delifeq().Key(s.prefix+"l:"+lease.Key).Value(lease.Token).Build()).AsInt64()
	return n == 1, err
}

func (s *Store) Publish(ctx context.Context, channel string, value []byte) error {
	if err := cache.CheckKey(ctx, channel); err != nil {
		return err
	}
	return s.client.Do(ctx, s.client.B().Publish().Channel(s.prefix+"c:"+channel).Message(string(value)).Build()).Error()
}

func (s *Store) Subscribe(ctx context.Context, channel string) (cache.Subscription, error) {
	if err := cache.CheckKey(ctx, channel); err != nil {
		return nil, err
	}
	channel = s.prefix + "c:" + channel
	f := subscription.New(ctx)
	detach := context.AfterFunc(s.life, func() { f.Stop(cache.ErrClosed) })
	ready := make(chan struct{})
	once := sync.Once{}
	receiveCtx := vk.WithOnSubscriptionHook(f.Context, func(ack vk.PubSubSubscription) {
		if ack.Kind == "subscribe" && ack.Channel == channel {
			once.Do(func() { close(ready) })
		}
	})
	go func() {
		err := s.client.Dedicated(func(conn vk.DedicatedClient) error {
			subscribe := conn.B().Subscribe().Channel(channel).Build()
			return conn.Receive(receiveCtx, subscribe, func(msg vk.PubSubMessage) {
				f.Offer([]byte(msg.Message))
			})
		})
		detach()
		f.Finish(err)
	}()
	select {
	case <-ready:
		return f, nil
	case <-f.Context.Done():
		return nil, context.Cause(f.Context)
	}
}
