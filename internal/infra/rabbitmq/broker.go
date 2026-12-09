// Package rabbitmq implements the platform messaging contracts using RabbitMQ Streams and AMQP.
package rabbitmq

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

type Config struct {
	StreamURL, AMQPURL string
	Partitions         int
	TLS                *tls.Config
}

type Broker struct {
	life       context.Context
	socketLife context.Context
	stop       context.CancelFunc
	readers    sync.WaitGroup
	cfg        Config
	mu         sync.Mutex
	closed     bool
	supervised bool
	env        *stream.Environment
	conn       *amqp.Connection
	writers    map[writerKey]*writer
}

func Open(cfg Config) (*Broker, error) {
	if err := (m.Shard{Stream: m.Raw}).Validate(cfg.Partitions); err != nil {
		return nil, err
	}
	for i, raw := range []string{cfg.StreamURL, cfg.AMQPURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User == nil {
			return nil, errors.New("invalid RabbitMQ endpoint or missing credentials")
		}
		valid := i == 0 && (u.Scheme == "rabbitmq-stream" || u.Scheme == "rabbitmq-stream+tls") || i == 1 && (u.Scheme == "amqp" || u.Scheme == "amqps")
		if !valid {
			return nil, errors.New("invalid RabbitMQ endpoint scheme")
		}
	}
	return newBroker(context.Background(), cfg), nil
}

// OpenQueues gives a worker the AMQP contract using only its runtime credential.
// The worker supervises reconnection so readiness follows the actual consumer.
func OpenQueues(ctx context.Context, endpoint string) (*Broker, error) {
	if err := ValidateEndpoint(endpoint, false); err != nil {
		return nil, err
	}
	b := newBroker(ctx, Config{AMQPURL: endpoint})
	b.supervised = true
	return b, nil
}

func newBroker(ctx context.Context, cfg Config) *Broker {
	life, stop := context.WithCancel(ctx)
	return &Broker{life: life, socketLife: ctx, stop: stop, cfg: cfg, writers: make(map[writerKey]*writer)}
}

func (b *Broker) environment() (*stream.Environment, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, m.ErrClosed
	}
	if b.env == nil {
		opts := stream.NewEnvironmentOptions().SetUri(b.cfg.StreamURL).SetRPCTimeout(5 * time.Second)
		opts.SetMaxConsumersPerClient(1).SetMaxProducersPerClient(1)
		opts.SingleLocatorAttempt = true
		if b.cfg.TLS != nil {
			opts.SetTLSConfig(b.cfg.TLS)
		}
		env, err := stream.NewEnvironment(opts)
		if err != nil {
			return nil, err
		}
		b.env = env
	}
	return b.env, nil
}

func (b *Broker) channel(ctx context.Context) (*amqp.Channel, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, m.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.conn == nil || b.conn.IsClosed() {
		c, err := dialAMQP(ctx, b.socketLife, b.cfg.AMQPURL, b.cfg.TLS)
		if err != nil {
			return nil, err
		}
		b.conn = c
	}
	return b.conn.Channel()
}

func (b *Broker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.stop()
	env, conn := b.env, b.conn
	writers := b.writers
	b.writers = nil
	b.mu.Unlock()
	b.readers.Wait()
	for _, w := range writers {
		w.mu.Lock()
		w.reset()
		w.mu.Unlock()
	}
	var err error
	if conn != nil && !conn.IsClosed() {
		err = conn.Close()
	}
	if env != nil {
		err = errors.Join(err, env.Close())
	}
	return err
}

func partitionName(s m.Shard) string { return fmt.Sprintf("things.%s-%d", s.Stream, s.Index) }
