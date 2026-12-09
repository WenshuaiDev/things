package main

import (
	"context"
	"errors"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/WenshuaiDev/things/internal/infra/observability"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

// Runtime workers consume existing queues for handlers declared by this assembly.
// Queue provisioning, persistent task status and scheduling have separate owners.
type workerQueues interface {
	Tasks(context.Context, string) (messaging.Receiver, error)
	Events(context.Context, string) (messaging.Receiver, error)
}

func (r *role) canReceive(b registry.WorkerBinding) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := r.index.Load()
	return r.readyLocked() && index != nil && index.AllowsWork(b)
}

func (r *role) consume(ctx context.Context, queues workerQueues, b registry.WorkerBinding, interval time.Duration) {
	open := queues.Tasks
	if b.Event != "" {
		open = queues.Events
	}
	for ctx.Err() == nil {
		if r.canReceive(b) {
			receiver, err := open(ctx, b.ID)
			if err == nil {
				err = r.receiveWork(ctx, receiver, b, interval)
				_ = receiver.Close() // return any unacknowledged delivery
			}
			if err != nil && ctx.Err() == nil && !errors.Is(err, errNotReady) {
				r.log.Warn("worker receiver unavailable", "binding", b.ID, "event", b.Event)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (r *role) receiveWork(ctx context.Context, receiver messaging.Receiver, b registry.WorkerBinding, interval time.Duration) error {
	for ctx.Err() == nil && r.canReceive(b) {
		// Recheck idle queues too when the database, cache or module loses readiness.
		poll, cancel := context.WithTimeout(ctx, interval)
		d, err := receiver.Next(poll)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			continue
		}
		if err != nil {
			return err
		}
		if err := r.dispatch(ctx, b, d); err != nil {
			return err
		}
	}
	return nil
}

func (r *role) dispatch(ctx context.Context, b registry.WorkerBinding, d messaging.Delivery) error {
	// Intake stops immediately on SIGTERM. An admitted handler owns the remaining
	// grace period, including its final acknowledgement.
	work, done, err := r.admit(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	defer done()
	index := r.index.Load()
	if index == nil || !index.AllowsWork(b) {
		return errNotReady
	}
	if b.Event == "" {
		work = observability.WithIDs(work, observability.IDs{Task: d.ID})
		err = index.RunTask(work, b.ID, d.Body)
	} else {
		err = index.Deliver(work, b.ID, b.Event, d.Body)
	}
	log := observability.Logger(work, r.log)
	if work.Err() != nil {
		return work.Err()
	}
	if err != nil {
		log.WarnContext(work, "handler failed", "binding", b.ID, "message_id", d.ID)
		return d.Retry()
	}
	if err := d.Ack(); err != nil {
		return err
	}
	log.InfoContext(work, "delivery handled", "binding", b.ID, "message_id", d.ID)
	return nil
}
