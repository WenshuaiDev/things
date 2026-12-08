package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/amqp"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/message"
	"github.com/rabbitmq/rabbitmq-stream-go-client/pkg/stream"
)

type writerKey struct {
	shard     m.Shard
	publisher string
}

type writer struct {
	mu       sync.Mutex
	producer *stream.Producer
	confirms stream.ChannelPublishConfirm
	closed   stream.ChannelClose
}

func (w *writer) reset() {
	if w.producer != nil {
		// A connection can deliver late confirmations while Close drains outstanding sends.
		ch := w.confirms
		go func() {
			for range ch {
			}
		}()
		_ = w.producer.Close()
		w.producer = nil
	}
}

func (b *Broker) Append(ctx context.Context, s m.Shard, publisher string, records []m.Record) error {
	if err := m.ValidateName(publisher); err != nil {
		return err
	}
	if err := m.ValidateBatch(s, b.cfg.Partitions, records); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	unhook := context.AfterFunc(b.life, cancel)
	defer func() { unhook(); cancel() }()
	key := writerKey{s, publisher}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return m.ErrClosed
	}
	w := b.writers[key]
	if w == nil {
		w = &writer{}
		b.writers[key] = w
	}
	b.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-w.closed:
		w.reset()
	default:
	}
	if w.producer == nil {
		env, err := b.environment()
		if err != nil {
			return err
		}
		opts := stream.NewProducerOptions().SetProducerName(publisher)
		opts.ExplicitPublishingIDs = true
		p, err := env.NewProducer(partitionName(s), opts)
		if err != nil {
			return err
		}
		w.producer = p
		w.confirms = p.NotifyPublishConfirmation()
		w.closed = p.NotifyClose()
	}
	for len(records) > 0 {
		n := min(len(records), 128)
		if err := w.send(ctx, publisher, records[:n]); err != nil {
			w.reset()
			return fmt.Errorf("%w: %w", m.ErrUnconfirmed, err)
		}
		records = records[n:]
	}
	return nil
}

func (w *writer) send(ctx context.Context, publisher string, records []m.Record) error {
	batch := make([]message.StreamMessage, len(records))
	pending := make(map[int64]bool, len(records))
	for i, r := range records {
		msg := amqp.NewMessage(r.Body)
		msg.SetPublishingId(r.ID)
		msg.ApplicationProperties = map[string]any{"publisher": publisher, "id": r.ID, "device": r.Device}
		batch[i] = msg
		pending[r.ID] = true
	}
	if err := w.producer.BatchSend(batch); err != nil {
		return err
	}
	for len(pending) > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-w.closed:
			return errors.New("stream publisher disconnected")
		case statuses, ok := <-w.confirms:
			if !ok {
				return errors.New("stream confirmation channel closed")
			}
			for _, s := range statuses {
				if !s.IsConfirmed() {
					return fmt.Errorf("publishing ID %d: %w", s.GetPublishingId(), s.GetError())
				}
				if !pending[s.GetPublishingId()] {
					return errors.New("unexpected stream confirmation")
				}
				delete(pending, s.GetPublishingId())
			}
		}
	}
	return nil
}
