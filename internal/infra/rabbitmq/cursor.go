package rabbitmq

import (
	"context"
	"errors"
	"sync"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/amqp"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

var invalidRecord = errors.New("invalid Things stream record")

type cursor struct {
	env     *stream.Environment
	sub     m.Subscription
	life    context.Context
	stop    context.CancelFunc
	entries chan m.Entry
	done    chan struct{}
	err     error // published by closing done
}

type streamSession struct {
	ctx          context.Context
	cancel       context.CancelFunc
	consumer     *stream.Consumer
	disconnected stream.ChannelClose
	failed       chan error
	mu           sync.Mutex
	epoch        uint64
	active       bool
	first        int64
}

func (b *Broker) Subscribe(ctx context.Context, sub m.Subscription) (m.Cursor, error) {
	if err := sub.Validate(b.cfg.Partitions); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, err := b.environment()
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, m.ErrClosed
	}
	life, stop := context.WithCancel(b.life)
	b.readers.Add(1)
	b.mu.Unlock()
	c := &cursor{env: env, sub: sub, life: life, stop: stop, entries: make(chan m.Entry), done: make(chan struct{})}
	s, err := c.open()
	if err != nil {
		stop()
		b.readers.Done()
		return nil, err
	}
	go func() {
		defer b.readers.Done()
		c.run(s)
	}()
	return c, nil
}

func (c *cursor) open() (*streamSession, error) {
	ctx, cancel := context.WithCancel(c.life)
	s := &streamSession{ctx: ctx, cancel: cancel, failed: make(chan error, 1)}
	update := func(name string, active bool) stream.OffsetSpecification {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.epoch++
		s.active = false
		first := c.sub.Start
		if active {
			off, err := c.env.QueryOffset(c.sub.Group, name)
			switch {
			case err == nil:
				first = off + 1
			case errors.Is(err, stream.OffsetNotFoundError):
			default:
				s.fail(err)
				return stream.OffsetSpecification{}.First()
			}
			s.active = true
		}
		s.first = first
		return stream.OffsetSpecification{}.Offset(first)
	}
	handle := func(cc stream.ConsumerContext, msg *amqp.Message) {
		off := cc.Consumer.GetOffset()
		s.mu.Lock()
		epoch := s.epoch
		deliver := s.active && off >= s.first
		s.mu.Unlock()
		if !deliver {
			return
		}
		id, ok := msg.ApplicationProperties["id"].(int64)
		device, _ := msg.ApplicationProperties["device"].(string)
		publisher, _ := msg.ApplicationProperties["publisher"].(string)
		if !ok || device == "" || publisher == "" || len(msg.Data) != 1 {
			s.fail(invalidRecord)
			return
		}
		entry := m.Entry{Record: m.Record{Device: device, ID: id, Body: msg.Data[0]}, Publisher: publisher, Offset: off, Commit: func(ctx context.Context) error {
			return c.commit(ctx, s, cc.Consumer, epoch, off)
		}}
		select {
		case c.entries <- entry:
		case <-s.ctx.Done():
		}
	}
	opts := stream.NewConsumerOptions().SetConsumerName(c.sub.Group).SetManualCommit()
	opts.SetInitialCredits(1).SetOffset(stream.OffsetSpecification{}.Offset(c.sub.Start))
	opts.SetSingleActiveConsumer(stream.NewSingleActiveConsumer(update))
	consumer, err := c.env.NewConsumer(partitionName(c.sub.Shard), handle, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	s.consumer = consumer
	s.disconnected = consumer.NotifyClose()
	return s, nil
}

func (s *streamSession) fail(err error) {
	s.cancel()
	select {
	case s.failed <- err:
	default:
	}
}

// StoreCustomOffset writes a one-way Stream protocol frame. Read the server's
// checkpoint before acknowledging the commit to the application.
func (c *cursor) commit(ctx context.Context, s *streamSession, consumer *stream.Consumer, epoch uint64, off int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active || s.epoch != epoch || s.ctx.Err() != nil {
		return m.ErrStale
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := consumer.StoreCustomOffset(off); err != nil {
		s.fail(err)
		return err
	}
	for {
		seen, err := c.env.QueryOffset(c.sub.Group, partitionName(c.sub.Shard))
		if err == nil && seen >= off {
			return nil
		}
		if err != nil && !errors.Is(err, stream.OffsetNotFoundError) {
			s.fail(err)
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return m.ErrStale
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func terminalStreamError(err error) bool {
	return errors.Is(err, invalidRecord) || errors.Is(err, stream.CodeAccessRefused) || errors.Is(err, stream.AuthenticationFailure) || errors.Is(err, stream.StreamDoesNotExist) || errors.Is(err, m.ErrClosed)
}

func (c *cursor) run(s *streamSession) {
	defer close(c.done)
	for {
		select {
		case <-c.life.Done():
		case <-s.disconnected:
		case err := <-s.failed:
			if terminalStreamError(err) {
				c.err = err
			}
		}
		s.cancel()
		_ = s.consumer.Close()
		if c.life.Err() != nil || c.err != nil {
			return
		}
		for {
			select {
			case <-c.life.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			var err error
			s, err = c.open()
			if err == nil {
				break
			}
			if terminalStreamError(err) {
				c.err = err
				return
			}
		}
	}
}

func (c *cursor) Next(ctx context.Context) (m.Entry, error) {
	select {
	case e := <-c.entries:
		return e, nil
	case <-ctx.Done():
		return m.Entry{}, ctx.Err()
	case <-c.done:
		if c.err != nil {
			return m.Entry{}, c.err
		}
		return m.Entry{}, m.ErrClosed
	}
}

func (c *cursor) Close() error {
	c.stop()
	<-c.done
	return nil
}
