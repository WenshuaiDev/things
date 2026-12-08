package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	m "github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/WenshuaiDev/things/internal/infra/messaging/memory"
)

type contracts interface {
	m.Streams
	m.TaskQueue
	m.EventExchange
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func bounded(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func nextEntry(t *testing.T, r m.Cursor, id int64) m.Entry {
	t.Helper()
	v, err := r.Next(bounded(t))
	must(t, err)
	if v.ID != id {
		t.Fatalf("offset %d has publishing ID %d, want %d", v.Offset, v.ID, id)
	}
	return v
}

func noEntry(t *testing.T, r m.Cursor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	v, err := r.Next(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected record %v: %v", v, err)
	}
}

func nextDelivery(t *testing.T, r m.Receiver, id string) m.Delivery {
	t.Helper()
	v, err := r.Next(bounded(t))
	must(t, err)
	if v.ID != id || string(v.Body) != id {
		t.Fatalf("delivered %q, %q; want %q", v.ID, v.Body, id)
	}
	return v
}

func quiet(t *testing.T, r m.Receiver, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	v, err := r.Next(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected no delivery: got %q, %v", v.ID, err)
	}
}

func sub(t *testing.T, b m.Streams, s m.Shard, group string, start int64) m.Cursor {
	t.Helper()
	r, err := b.Subscribe(bounded(t), m.Subscription{Shard: s, Group: group, Start: start})
	must(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func checkContract(t *testing.T, b contracts, prefix string) {
	t.Helper()
	ctx := t.Context()
	t.Run("unconfigured-routing", func(t *testing.T) {
		msg := m.Message{ID: "unconfigured"}
		if err := b.Publish(ctx, "unbound", msg); !errors.Is(err, m.ErrUnroutable) {
			t.Fatalf("unbound event: %v", err)
		}
		if err := b.Enqueue(ctx, "undeclared", msg, time.Time{}); !errors.Is(err, m.ErrUnroutable) {
			t.Fatalf("undeclared task: %v", err)
		}
	})
	t.Run("stream", func(t *testing.T) {
		device := "device-17"
		i, err := m.Partition(device, 2)
		must(t, err)
		shard := m.Shard{Stream: m.Standard, Index: i}
		records := []m.Record{}
		for n := int64(1); n <= 4; n++ {
			records = append(records, m.Record{Device: device, ID: n, Body: []byte(fmt.Sprint(n))})
		}
		must(t, b.Append(ctx, shard, "upstream", records))
		must(t, b.Append(ctx, shard, "upstream", records))
		reader := sub(t, b, shard, "sink", 0)
		one := nextEntry(t, reader, 1)
		if one.Publisher != "upstream" || one.Device != device || string(one.Body) != "1" {
			t.Fatalf("wrong envelope: %+v", one)
		}
		must(t, one.Commit(bounded(t)))
		two := nextEntry(t, reader, 2)
		must(t, two.Commit(bounded(t)))
		three := nextEntry(t, reader, 3)
		standby := sub(t, b, shard, "sink", 0)
		noEntry(t, standby)
		other := sub(t, b, shard, "archive", two.Offset)
		for _, n := range []int64{2, 3, 4} {
			nextEntry(t, other, n)
		}
		noEntry(t, other)
		must(t, reader.Close())
		if err := three.Commit(ctx); !errors.Is(err, m.ErrStale) {
			t.Fatalf("old checkpoint: %v", err)
		}
		again := nextEntry(t, standby, 3)
		last := nextEntry(t, standby, 4)
		if again.Offset != three.Offset || last.Offset <= again.Offset {
			t.Fatal("takeover offset or order changed")
		}
		must(t, last.Commit(bounded(t)))
		noEntry(t, standby)
		must(t, b.Append(ctx, shard, "another", records[:1]))
		independent := nextEntry(t, standby, 1)
		if independent.Publisher != "another" {
			t.Fatal("publishers shared a sequence")
		}
		fresh := sub(t, b, shard, "no-checkpoint", one.Offset)
		nextEntry(t, fresh, 1)
		must(t, fresh.Close())
		since := sub(t, b, shard, "no-checkpoint", last.Offset)
		nextEntry(t, since, 4)
		older := sub(t, b, shard, "sink", one.Offset)
		noEntry(t, older)
		must(t, standby.Close())
		nextEntry(t, older, 1)
		if err := b.Append(ctx, m.Shard{Stream: m.Standard, Index: 1 - i}, "upstream", records); err == nil {
			t.Fatal("wrong device partition accepted")
		}
		if err := b.Append(ctx, shard, "upstream", []m.Record{records[1], records[0]}); err == nil {
			t.Fatal("reversed publishing IDs accepted")
		}
	})
	t.Run("tasks", func(t *testing.T) {
		kind := prefix + "-calc"
		policy := m.RetryPolicy{Retries: 2, MinDelay: 150 * time.Millisecond, MaxDelay: 300 * time.Millisecond}
		must(t, b.DeclareTask(ctx, kind, policy))
		must(t, b.DeclareTask(ctx, kind, policy))
		r, err := b.Tasks(ctx, kind)
		must(t, err)
		defer r.Close()
		dead, err := b.DeadLetters(ctx, kind)
		must(t, err)
		defer dead.Close()
		msg := m.Message{ID: "fail", Body: []byte("fail")}
		due := time.Now().Add(250 * time.Millisecond)
		must(t, b.Enqueue(ctx, kind, msg, due))
		quiet(t, r, 40*time.Millisecond)
		for attempt := int64(1); attempt <= 3; attempt++ {
			v := nextDelivery(t, r, "fail")
			now := time.Now()
			if now.Before(due.Add(-5*time.Millisecond)) || v.Attempt != attempt {
				t.Fatalf("attempt %d, want %d at/after %s, saw %s", v.Attempt, attempt, due, now)
			}
			t.Logf("task attempt=%d observed=%s", attempt, now.UTC().Format(time.RFC3339Nano))
			due = now.Add(min(policy.MinDelay*time.Duration(attempt), policy.MaxDelay))
			must(t, v.Retry())
		}
		letter := nextDelivery(t, dead, "fail")
		if letter.Reason != "delivery_limit" || letter.Attempt != 4 {
			t.Fatalf("dead letter reason %q, delivery attempt %d", letter.Reason, letter.Attempt)
		}
		must(t, letter.Ack())
		quiet(t, r, 80*time.Millisecond)
		must(t, b.Enqueue(ctx, kind, m.Message{ID: "recover", Body: []byte("recover")}, time.Time{}))
		nextDelivery(t, r, "recover")
		must(t, r.Close())
		takeover, err := b.Tasks(ctx, kind)
		must(t, err)
		defer takeover.Close()
		v := nextDelivery(t, takeover, "recover")
		must(t, v.Ack())
		quiet(t, takeover, 80*time.Millisecond)
		if err := b.Enqueue(ctx, "no-such-task", msg, time.Time{}); !errors.Is(err, m.ErrUnroutable) {
			t.Fatalf("unroutable task: %v", err)
		}
	})
	t.Run("no-task-retries", func(t *testing.T) {
		kind := prefix + "-once"
		policy := m.RetryPolicy{MinDelay: time.Millisecond, MaxDelay: time.Millisecond}
		must(t, b.DeclareTask(ctx, kind, policy))
		r, err := b.Tasks(ctx, kind)
		must(t, err)
		defer r.Close()
		dead, err := b.DeadLetters(ctx, kind)
		must(t, err)
		defer dead.Close()
		must(t, b.Enqueue(ctx, kind, m.Message{ID: "bad", Body: []byte("bad")}, time.Time{}))
		v := nextDelivery(t, r, "bad")
		must(t, v.Retry())
		if err := v.Ack(); !errors.Is(err, m.ErrStale) {
			t.Fatalf("acknowledged an already settled delivery: %v", err)
		}
		d := nextDelivery(t, dead, "bad")
		must(t, d.Ack())
		quiet(t, r, 50*time.Millisecond)
		if err := b.Enqueue(ctx, kind, m.Message{ID: strings.Repeat("x", 256)}, time.Time{}); err == nil {
			t.Fatal("oversize message ID accepted")
		}
	})
	t.Run("events", func(t *testing.T) {
		for _, s := range []string{prefix + "-slow", prefix + "-fast"} {
			must(t, b.Bind(ctx, s, "alarm"))
		}
		slow, err := b.Events(ctx, prefix+"-slow")
		must(t, err)
		defer slow.Close()
		fast, err := b.Events(ctx, prefix+"-fast")
		must(t, err)
		defer fast.Close()
		for _, id := range []string{"event-1", "event-2"} {
			must(t, b.Publish(ctx, "alarm", m.Message{ID: id, Body: []byte(id)}))
		}
		held := nextDelivery(t, slow, "event-1")
		for _, id := range []string{"event-1", "event-2"} {
			v := nextDelivery(t, fast, id)
			must(t, v.Ack())
		}
		must(t, held.Ack())
		v := nextDelivery(t, slow, "event-2")
		must(t, v.Ack())
		for i := 0; i < 12; i++ {
			err := b.Publish(ctx, "unused", m.Message{ID: "unrouted"})
			if !errors.Is(err, m.ErrUnroutable) {
				t.Fatalf("unroutable publish %d: %v", i, err)
			}
		}
	})
}

func TestMemoryContract(t *testing.T) {
	b, err := memory.New(2)
	must(t, err)
	checkContract(t, b, "memory")
}
