// Package memory provides an in-process broker for contract and business tests.
package memory

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
)

type logRecord struct {
	record    m.Record
	publisher string
}

type log struct {
	entries []logRecord
	high    map[string]int64
	groups  map[string]*group
}

type group struct {
	committed bool
	next      int64
	readers   []*cursor
}

type Broker struct {
	mu         sync.Mutex
	partitions int
	changed    chan struct{}
	logs       map[m.Shard]*log
	queues     map[string]*queue
	bindings   map[string]map[string]bool
}

func New(partitions int) (*Broker, error) {
	if err := (m.Shard{Stream: m.Raw}).Validate(partitions); err != nil {
		return nil, err
	}
	return &Broker{partitions: partitions, changed: make(chan struct{}), logs: make(map[m.Shard]*log), queues: make(map[string]*queue), bindings: make(map[string]map[string]bool)}, nil
}

func (b *Broker) notify() { close(b.changed); b.changed = make(chan struct{}) }
func (b *Broker) log(s m.Shard) *log {
	l := b.logs[s]
	if l == nil {
		l = &log{high: make(map[string]int64), groups: make(map[string]*group)}
		b.logs[s] = l
	}
	return l
}

func (b *Broker) Append(ctx context.Context, s m.Shard, publisher string, records []m.Record) error {
	if err := m.ValidateName(publisher); err != nil {
		return err
	}
	if err := m.ValidateBatch(s, b.partitions, records); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	l := b.log(s)
	for _, r := range records {
		if high, exists := l.high[publisher]; exists && r.ID <= high {
			continue
		}
		r.Body = bytes.Clone(r.Body)
		l.entries = append(l.entries, logRecord{r, publisher})
		l.high[publisher] = r.ID
	}
	b.notify()
	return nil
}

type cursor struct {
	b      *Broker
	l      *log
	g      *group
	next   int64
	closed bool
}

func (b *Broker) Subscribe(ctx context.Context, s m.Subscription) (m.Cursor, error) {
	if err := s.Validate(b.partitions); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l := b.log(s.Shard)
	g := l.groups[s.Group]
	if g == nil {
		g = &group{}
		l.groups[s.Group] = g
	}
	start := s.Start
	if g.committed {
		start = g.next
	}
	c := &cursor{b: b, l: l, g: g, next: start}
	g.readers = append(g.readers, c)
	b.notify()
	return c, nil
}

func (c *cursor) Next(ctx context.Context) (m.Entry, error) {
	b := c.b
	for {
		b.mu.Lock()
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			return m.Entry{}, err
		}
		if c.closed {
			b.mu.Unlock()
			return m.Entry{}, m.ErrClosed
		}
		if c.g.readers[0] == c && c.next < int64(len(c.l.entries)) {
			off := c.next
			c.next++
			r := c.l.entries[off]
			r.record.Body = bytes.Clone(r.record.Body)
			b.mu.Unlock()
			return m.Entry{Record: r.record, Publisher: r.publisher, Offset: off, Commit: func(ctx context.Context) error {
				b.mu.Lock()
				defer b.mu.Unlock()
				if err := ctx.Err(); err != nil {
					return err
				}
				if c.closed || c.g.readers[0] != c {
					return m.ErrStale
				}
				c.g.committed = true
				c.g.next = max(c.g.next, off+1)
				return nil
			}}, nil
		}
		ch := b.changed
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return m.Entry{}, ctx.Err()
		case <-ch:
		}
	}
}

func (c *cursor) Close() error {
	c.b.mu.Lock()
	defer c.b.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	for i, r := range c.g.readers {
		if r == c {
			c.g.readers = append(c.g.readers[:i], c.g.readers[i+1:]...)
			if i == 0 && len(c.g.readers) > 0 && c.g.committed {
				c.g.readers[0].next = c.g.next
			}
			break
		}
	}
	c.b.notify()
	return nil
}

type queued struct {
	key     string
	msg     m.Message
	at      time.Time
	attempt int64
	reason  string
}

type queue struct {
	items  []*queued
	policy m.RetryPolicy
	dead   *queue
}

func (b *Broker) DeclareTask(ctx context.Context, kind string, p m.RetryPolicy) error {
	if err := m.ValidateName(kind); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if q := b.queues["task/"+kind]; q != nil {
		if q.policy != p {
			return errors.New("task queue policy mismatch")
		}
		return nil
	}
	dead := &queue{}
	b.queues["dead/"+kind] = dead
	b.queues["task/"+kind] = &queue{policy: p, dead: dead}
	return nil
}

func (b *Broker) Bind(ctx context.Context, subscriber, key string) error {
	if err := m.ValidateName(subscriber); err != nil {
		return err
	}
	if err := m.ValidateName(key); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	name := "event/" + subscriber
	if b.queues[name] == nil {
		b.queues[name] = &queue{}
	}
	if b.bindings[key] == nil {
		b.bindings[key] = map[string]bool{}
	}
	b.bindings[key][name] = true
	return nil
}

func (q *queue) put(msg m.Message, key string, at time.Time) {
	msg.Body = bytes.Clone(msg.Body)
	q.items = append(q.items, &queued{msg: msg, key: key, at: at, attempt: 1})
}

func (b *Broker) Publish(ctx context.Context, key string, msg m.Message) error {
	if err := m.ValidateName(key); err != nil {
		return err
	}
	if err := msg.Validate(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(b.bindings[key]) == 0 {
		return m.ErrUnroutable
	}
	for name := range b.bindings[key] {
		b.queues[name].put(msg, key, time.Time{})
	}
	b.notify()
	return nil
}

func (b *Broker) Enqueue(ctx context.Context, kind string, msg m.Message, at time.Time) error {
	if err := m.ValidateName(kind); err != nil {
		return err
	}
	if err := msg.Validate(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	q := b.queues["task/"+kind]
	if q == nil {
		return m.ErrUnroutable
	}
	q.put(msg, kind, at)
	b.notify()
	return nil
}

func (b *Broker) Tasks(ctx context.Context, kind string) (m.Receiver, error) {
	return b.receive(ctx, "task/", kind)
}

func (b *Broker) DeadLetters(ctx context.Context, kind string) (m.Receiver, error) {
	return b.receive(ctx, "dead/", kind)
}

func (b *Broker) Events(ctx context.Context, sub string) (m.Receiver, error) {
	return b.receive(ctx, "event/", sub)
}

func (b *Broker) receive(ctx context.Context, prefix, name string) (m.Receiver, error) {
	if err := m.ValidateName(name); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q := b.queues[prefix+name]
	if q == nil {
		return nil, m.ErrUnroutable
	}
	return &receiver{b: b, q: q}, nil
}

type receiver struct {
	b       *Broker
	q       *queue
	pending *queued
	closed  bool
}

func (r *receiver) Next(ctx context.Context) (m.Delivery, error) {
	b := r.b
	for {
		b.mu.Lock()
		if err := ctx.Err(); err != nil {
			b.mu.Unlock()
			return m.Delivery{}, err
		}
		if r.closed {
			b.mu.Unlock()
			return m.Delivery{}, m.ErrClosed
		}
		var earliest time.Time
		if r.pending == nil {
			now := time.Now()
			for i, item := range r.q.items {
				if item.at.After(now) {
					if earliest.IsZero() || item.at.Before(earliest) {
						earliest = item.at
					}
					continue
				}
				r.q.items = append(r.q.items[:i], r.q.items[i+1:]...)
				r.pending = item
				msg := item.msg
				msg.Body = bytes.Clone(msg.Body)
				delivery := m.Delivery{
					Message: msg, RoutingKey: item.key, Attempt: item.attempt, Reason: item.reason,
					Ack:   func() error { return r.settle(item, false) },
					Retry: func() error { return r.settle(item, true) },
				}
				b.mu.Unlock()
				return delivery, nil
			}
		}
		ch := b.changed
		b.mu.Unlock()
		var due <-chan time.Time
		var timer *time.Timer
		if !earliest.IsZero() {
			timer = time.NewTimer(time.Until(earliest))
			due = timer.C
		}
		select {
		case <-ctx.Done():
		case <-ch:
		case <-due:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (r *receiver) settle(item *queued, retry bool) error {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.closed || r.pending != item {
		return m.ErrStale
	}
	if retry {
		r.requeue(item)
	}
	r.pending = nil
	r.b.notify()
	return nil
}

func (r *receiver) requeue(item *queued) {
	q := r.q
	// Each delivery has a fresh identity, including redelivery to the same receiver.
	next := *item
	if q.dead != nil && item.attempt > int64(q.policy.Retries) {
		next.reason = "delivery_limit"
		next.attempt++
		next.at = time.Time{}
		q.dead.items = append(q.dead.items, &next)
		return
	}
	next.at = time.Now().Add(min(q.policy.MaxDelay, q.policy.MinDelay*time.Duration(item.attempt)))
	next.attempt++
	q.items = append(q.items, &next)
}

func (r *receiver) Close() error {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if !r.closed {
		if r.pending != nil {
			r.requeue(r.pending)
			r.pending = nil
		}
		r.closed = true
		r.b.notify()
	}
	return nil
}
