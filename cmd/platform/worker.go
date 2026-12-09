package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/WenshuaiDev/things/internal/infra/observability"
	"github.com/WenshuaiDev/things/internal/infra/rabbitmq"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

var errEventMismatch = errors.New("unexpected event routing key")

func receiverName(b registry.WorkerBinding) string {
	if b.Event == "" {
		return "task_consumer." + b.ID
	}
	return "event_consumer." + b.ID
}

// Try each binding once. While any registration is failing, only those failed
// bindings retry. Healthy peers can then take outstanding deliveries without
// this replica repeatedly consuming their redelivery allowance.
func (r *role) receiverGate(b registry.WorkerBinding, first bool) (required bool, wait string, ready bool, changed <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	index := r.index.Load()
	if index == nil {
		return true, "waiting for installed worker bindings", false, r.changed
	}
	if !index.AllowsWork(b) {
		return false, "module operation disabled", false, r.changed
	}
	for _, d := range r.checks {
		if !d.optional && !r.states[d.name].Up {
			return true, "waiting for worker dependencies", false, r.changed
		}
	}
	if r.draining {
		return true, "draining", false, r.changed
	}
	if !first && !r.states[receiverName(b)].failed {
		for _, state := range r.states {
			if state.Required && state.failed {
				return true, "waiting for other active consumers", false, r.changed
			}
		}
	}
	return true, "", r.readyLocked(), r.changed
}

func (r *role) consume(ctx context.Context, endpoint string, b registry.WorkerBinding, interval, timeout time.Duration) {
	name := receiverName(b)
	first := true
	for ctx.Err() == nil {
		required, wait, _, changed := r.receiverGate(b, first)
		if wait != "" {
			r.setDependency(name, required, false, wait, false)
			select {
			case <-ctx.Done():
			case <-changed:
			case <-time.After(interval):
			}
			continue
		}
		first = false
		err := r.runReceiver(ctx, endpoint, b, interval, timeout)
		if err == nil || errors.Is(err, errNotReady) || ctx.Err() != nil {
			r.setDependency(name, true, false, "receiver stopped", false)
			continue
		}
		reason := "AMQP consumer registration or session unavailable"
		delay := interval
		if errors.Is(err, errEventMismatch) {
			reason = err.Error()
			// Closing the receiver returned the unacknowledged delivery. Give
			// its original consumer time to take it before probing again.
			delay = max(interval, 5*time.Second)
		}
		r.setDependency(name, true, false, reason, true)
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
	}
}

func (r *role) runReceiver(ctx context.Context, endpoint string, b registry.WorkerBinding, interval, timeout time.Duration) error {
	session, stop := context.WithCancel(r.workCtx)
	queues, err := rabbitmq.OpenQueues(session, endpoint)
	if err != nil {
		stop()
		return err
	}
	defer func() {
		stop()
		_ = queues.Close()
	}()
	open := queues.Tasks
	if b.Event != "" {
		open = queues.Events
	}
	// Bound registration (including basic.consume). Once registered, the
	// session belongs to admitted work and survives intake cancellation.
	attempt, cancel := context.WithTimeout(ctx, timeout)
	abort := context.AfterFunc(attempt, stop)
	receiver, err := open(attempt, b.ID)
	abort()
	attemptErr := attempt.Err()
	cancel()
	if err != nil {
		return err
	}
	defer func() {
		timer := time.AfterFunc(timeout, stop)
		defer timer.Stop()
		_ = receiver.Close() // return unacknowledged deliveries and flush earlier ACKs
	}()
	if attemptErr != nil {
		return attemptErr
	}
	r.setDependency(receiverName(b), true, true, "", false)
	return r.receiveWork(ctx, receiver, b, interval)
}

func (r *role) receiveWork(ctx context.Context, receiver messaging.Receiver, b registry.WorkerBinding, interval time.Duration) error {
	for ctx.Err() == nil {
		_, wait, ready, changed := r.receiverGate(b, false)
		if wait != "" {
			return nil
		}
		if !ready {
			select {
			case <-ctx.Done():
				return nil
			case <-changed:
				continue
			case <-time.After(interval):
				continue
			}
		}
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
		if d.RoutingKey != b.Event {
			return fmt.Errorf("%w for subscription %s: got %q, expected %q", errEventMismatch, b.ID, d.RoutingKey, b.Event)
		}
		err = index.Deliver(work, b.ID, d.RoutingKey, d.Body)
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
