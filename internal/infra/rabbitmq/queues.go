package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	tasks   = "things.tasks"
	dead    = "things.dead"
	events  = "things.events"
	ingress = "things.mqtt.in"
)

func exchange(ch *amqp.Channel, name string) error {
	return ch.ExchangeDeclare(name, "direct", true, false, false, false, nil)
}

func quorum(ch *amqp.Channel, name string, args amqp.Table) error {
	if args == nil {
		args = amqp.Table{}
	}
	args["x-queue-type"] = "quorum"
	_, err := ch.QueueDeclare(name, true, false, false, false, args)
	return err
}

// DeclareIngress provisions the durable queue the gateway is allowed to read.
// Device/MQTT routing is installed by the device integration.
func (b *Broker) DeclareIngress(ctx context.Context) error {
	ch, err := b.channel(ctx)
	if err != nil {
		return err
	}
	defer ch.Close()
	return quorum(ch, ingress, nil)
}

func (b *Broker) DeclareTask(ctx context.Context, kind string, p m.RetryPolicy) error {
	if err := m.ValidateName(kind); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	ch, err := b.channel(ctx)
	if err != nil {
		return err
	}
	defer ch.Close()
	for _, ex := range []string{tasks, dead} {
		if err := exchange(ch, ex); err != nil {
			return err
		}
	}
	dlq := "things.dlq." + kind
	if err := quorum(ch, dlq, amqp.Table{"x-delivery-limit": int32(-1)}); err != nil {
		return err
	}
	if err := ch.QueueBind(dlq, kind, dead, false, nil); err != nil {
		return err
	}
	q := "things.task." + kind
	args := amqp.Table{
		"x-delivery-limit":          int32(p.Retries),
		"x-delayed-retry-type":      "failed",
		"x-delayed-retry-min":       p.MinDelay.Milliseconds(),
		"x-delayed-retry-max":       p.MaxDelay.Milliseconds(),
		"x-dead-letter-exchange":    dead,
		"x-dead-letter-routing-key": kind,
		"x-dead-letter-strategy":    "at-least-once",
		"x-overflow":                "reject-publish",
	}
	if err := quorum(ch, q, args); err != nil {
		return err
	}
	return ch.QueueBind(q, kind, tasks, false, nil)
}

func (b *Broker) Bind(ctx context.Context, subscriber, key string) error {
	if err := m.ValidateName(subscriber); err != nil {
		return err
	}
	if err := m.ValidateName(key); err != nil {
		return err
	}
	ch, err := b.channel(ctx)
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := exchange(ch, events); err != nil {
		return err
	}
	q := "things.sub." + subscriber
	if err := quorum(ch, q, amqp.Table{"x-delivery-limit": int32(-1)}); err != nil {
		return err
	}
	return ch.QueueBind(q, key, events, false, nil)
}

func (b *Broker) Enqueue(ctx context.Context, kind string, msg m.Message, at time.Time) error {
	var headers amqp.Table
	if !at.IsZero() {
		headers = amqp.Table{"x-opt-delivery-time": at.Add(time.Millisecond - time.Nanosecond).UnixMilli()}
	}
	return b.publish(ctx, tasks, kind, msg, headers)
}

func (b *Broker) Publish(ctx context.Context, key string, msg m.Message) error {
	return b.publish(ctx, events, key, msg, nil)
}

func (b *Broker) publish(ctx context.Context, ex, key string, msg m.Message, headers amqp.Table) error {
	if err := m.ValidateName(key); err != nil {
		return err
	}
	if err := msg.Validate(); err != nil {
		return err
	}
	ch, err := b.channel(ctx)
	if err != nil {
		return err
	}
	defer ch.Close()
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	returns := ch.NotifyReturn(make(chan amqp.Return, 1))
	confirmed := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
	if err = ch.Confirm(false); err != nil {
		return err
	}
	err = ch.PublishWithContext(ctx, ex, key, true, false, amqp.Publishing{MessageId: msg.ID, Body: msg.Body, DeliveryMode: amqp.Persistent, Headers: headers})
	if err != nil {
		return fmt.Errorf("%w: %w", m.ErrUnconfirmed, err)
	}
	// The native dispatcher buffers basic.return before it dispatches basic.ack.
	// Use one outstanding dispatch per channel so both responses identify this message.
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", m.ErrUnconfirmed, ctx.Err())
	case ret, ok := <-returns:
		if !ok {
			return publishClose(closed)
		}
		return fmt.Errorf("%w: %s (%s/%s)", m.ErrUnroutable, ret.ReplyText, ex, key)
	case ack, ok := <-confirmed:
		if !ok {
			return publishClose(closed)
		}
		if !ack.Ack {
			return m.ErrUnconfirmed
		}
		select {
		case ret, ok := <-returns:
			if ok {
				return fmt.Errorf("%w: %s (%s/%s)", m.ErrUnroutable, ret.ReplyText, ex, key)
			}
		default:
		}
		return nil
	}
}

// An abnormal channel-close notification is buffered before the return and
// confirm channels close. Distinguish a missing exchange from a lost connection.
func publishClose(closed <-chan *amqp.Error) error {
	select {
	case err := <-closed:
		if err != nil {
			switch err.Code {
			case amqp.NotFound:
				return fmt.Errorf("%w: %w", m.ErrUnroutable, err)
			case amqp.AccessRefused:
				return err
			default:
				return fmt.Errorf("%w: %w", m.ErrUnconfirmed, err)
			}
		}
	default:
	}
	return m.ErrUnconfirmed
}

type receiver struct {
	b     *Broker
	queue string
	life  context.Context
	stop  context.CancelFunc
	mu    sync.Mutex
	ch    *amqp.Channel
	msgs  <-chan amqp.Delivery
}

func (b *Broker) Tasks(ctx context.Context, kind string) (m.Receiver, error) {
	return b.receive(ctx, "things.task.", kind)
}

func (b *Broker) DeadLetters(ctx context.Context, kind string) (m.Receiver, error) {
	return b.receive(ctx, "things.dlq.", kind)
}

func (b *Broker) Events(ctx context.Context, sub string) (m.Receiver, error) {
	return b.receive(ctx, "things.sub.", sub)
}

func (b *Broker) receive(ctx context.Context, prefix, name string) (m.Receiver, error) {
	if err := m.ValidateName(name); err != nil {
		return nil, err
	}
	life, stop := context.WithCancel(context.Background())
	r := &receiver{b: b, queue: prefix + name, life: life, stop: stop}
	if err := r.open(ctx); err != nil {
		stop()
		return nil, err
	}
	return r, nil
}

func (r *receiver) open(ctx context.Context) error {
	if r.life.Err() != nil {
		return m.ErrClosed
	}
	// This receiver owns the channel. Its close requeues outstanding deliveries
	// and ends the consumer without a second, concurrent basic.cancel.
	ch, err := r.b.channel(ctx)
	if err != nil {
		return err
	}
	if err = ch.Qos(1, 0, false); err == nil {
		r.msgs, err = ch.Consume(r.queue, "", false, false, false, false, nil)
	}
	if err != nil {
		_ = ch.Close()
		var a *amqp.Error
		if errors.As(err, &a) && a.Code == 404 {
			return fmt.Errorf("%w: %w", m.ErrUnroutable, err)
		}
		return err
	}
	r.ch = ch
	return nil
}

func (r *receiver) Next(ctx context.Context) (m.Delivery, error) {
	for {
		if r.life.Err() != nil {
			return m.Delivery{}, m.ErrClosed
		}
		if err := ctx.Err(); err != nil {
			return m.Delivery{}, err
		}
		r.mu.Lock()
		if r.ch == nil {
			err := r.open(ctx)
			if err != nil {
				r.mu.Unlock()
				var a *amqp.Error
				if errors.Is(err, m.ErrClosed) || errors.Is(err, m.ErrUnroutable) || errors.As(err, &a) && a.Code == 403 {
					return m.Delivery{}, err
				}
				select {
				case <-ctx.Done():
				case <-r.life.Done():
				case <-time.After(100 * time.Millisecond):
				}
				continue
			}
		}
		ch, msgs := r.ch, r.msgs
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return m.Delivery{}, ctx.Err()
		case <-r.life.Done():
			return m.Delivery{}, m.ErrClosed
		case d, ok := <-msgs:
			if ok {
				return delivery(ch, d), nil
			}
			if r.b.supervised {
				return m.Delivery{}, m.ErrClosed
			}
			r.mu.Lock()
			if r.ch == ch {
				r.ch = nil
			}
			r.mu.Unlock()
			_ = ch.Close()
		}
	}
}

func delivery(ch *amqp.Channel, d amqp.Delivery) m.Delivery {
	var mu sync.Mutex
	settled := false
	settle := func(retry bool) error {
		mu.Lock()
		defer mu.Unlock()
		if settled || ch.IsClosed() {
			return m.ErrStale
		}
		settled = true
		if retry {
			return d.Reject(true)
		}
		return d.Ack(false)
	}
	failures, _ := d.Headers["x-delivery-count"].(int64)
	reason, _ := d.Headers["x-first-death-reason"].(string)
	return m.Delivery{
		Message: m.Message{ID: d.MessageId, Body: d.Body}, RoutingKey: d.RoutingKey,
		Attempt: 1 + failures, Reason: reason,
		Ack:   func() error { return settle(false) },
		Retry: func() error { return settle(true) },
	}
}

func (r *receiver) Close() error {
	r.stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ch == nil || r.ch.IsClosed() {
		return nil
	}
	return r.ch.Close()
}
