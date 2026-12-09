//go:build postgres_integration && !things_required

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/infra/messaging"
	"github.com/WenshuaiDev/things/internal/infra/rabbitmq"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	amqp "github.com/rabbitmq/amqp091-go"
)

func TestWorkerBindings(t *testing.T) {
	path := os.Getenv("THINGS_TEST_ROLE_CONFIG")
	if path == "" {
		t.Skip("runs in ./dev test-roles with the four real middleware services")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	db := openTestDB(t, os.Getenv("THINGS_POSTGRES_DSN"))
	// Only the fixture installer gets this credential. The worker loads the
	// read-only connection from its normal startup configuration.
	t.Setenv("THINGS_POSTGRES_DSN", "")
	if err := os.Unsetenv("THINGS_POSTGRES_DSN"); err != nil {
		t.Fatal(err)
	}
	o, err := parseStart("server", []string{"--config", path, "--roles", "worker"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := o.settings.secret("rabbitmq_amqp_url")
	if err != nil {
		t.Fatal(err)
	}
	queues, err := rabbitmq.OpenQueues(ctx, endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer queues.Close()
	const task, subscription, event = "example.lookup", "example.labels", "labels.changed"
	policy := messaging.RetryPolicy{Retries: 2, MinDelay: 20 * time.Millisecond, MaxDelay: 80 * time.Millisecond}
	longName := strings.Repeat("a", 96)
	if err := queues.DeclareTask(ctx, longName, policy); err != nil {
		t.Fatal(err)
	}
	if err := queues.Bind(ctx, longName, longName); err != nil {
		t.Fatal(err)
	}
	if err := queues.DeclareTask(ctx, task, policy); err != nil {
		t.Fatal(err)
	}
	if err := queues.Bind(ctx, subscription, event); err != nil {
		t.Fatal(err)
	}
	handled := make(chan string, 4)
	assembly := mustAssemble(t, exampleAssembly(func(value string) { handled <- value }))
	if _, err := assembly.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "worker.log")
	f, err := os.Create(logFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	start := func(edition *registry.Assembly, conditions registry.Conditions) (*role, func()) {
		t.Helper()
		r := newRole("worker", slog.New(slog.NewJSONHandler(f, nil)))
		if err := r.configure(o, edition, conditions); err != nil {
			t.Fatal(err)
		}
		p := processes{roles: []*role{r}}
		p.start(50*time.Millisecond, 2*time.Second)
		stop := sync.OnceFunc(func() { p.drain(time.Second); p.close() })
		t.Cleanup(stop)
		return r, stop
	}
	awaitReady := func(r *role) {
		t.Helper()
		for !r.status().Ready {
			if ctx.Err() != nil {
				t.Fatalf("worker: %+v", r.status())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	disabled, stop := start(assembly, registry.Conditions{})
	awaitReady(disabled)
	publishPair := func(prefix string) {
		t.Helper()
		if err := queues.Enqueue(ctx, task, messaging.Message{ID: prefix + "-task", Body: []byte("P01")}, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if err := queues.Publish(ctx, event, messaging.Message{ID: prefix + "-event", Body: []byte("P01")}); err != nil {
			t.Fatal(err)
		}
	}
	publishPair("held")
	conn, err := amqp.Dial(endpoint)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		stop()
		t.Fatal(err)
	}
	defer ch.Close()
	for _, name := range []string{"things.task." + task, "things.sub." + subscription} {
		state, err := ch.QueueInspect(name)
		if err != nil || state.Messages != 1 || state.Consumers != 0 {
			stop()
			t.Fatalf("unlicensed queue %s: %+v %v", name, state, err)
		}
	}
	stop()
	o.settings["rabbitmq_amqp_url"] = os.Getenv("THINGS_TEST_RECEIVER_AMQP")
	conditions := registry.Conditions{ValidLicense: true, Granted: map[string]bool{"example": true}, Ready: map[string]bool{"example-runner": true, "catalog-runtime": true}}
	active, stop := start(assembly, conditions)
	for {
		s := active.status()
		if !s.Ready && s.Dependencies["rabbitmq_amqp"].Up && s.Dependencies["task_consumer."+task].Failures > 0 && s.Dependencies["event_consumer."+subscription].Failures > 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("inspectable queues with denied consumers: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, name := range []string{"things.task." + task, "things.sub." + subscription} {
		state, err := ch.QueueInspect(name)
		if err != nil || state.Messages != 1 || state.Consumers != 0 {
			t.Fatalf("read-denied queue %s: %+v %v", name, state, err)
		}
	}
	mark := func(stage string) {
		t.Helper()
		if err := os.WriteFile("/work/roles-"+stage, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mark("read-denied")
	// The operator grants just one binding at a time. Leave the restricted
	// worker running and take the original delivery through a healthy peer.
	for _, phase := range []struct {
		kind, id, allowed, denied string
		open                      func(context.Context, string) (messaging.Receiver, error)
	}{
		{"task", task, "task_consumer." + task, "event_consumer." + subscription, queues.Tasks},
		{"event", subscription, "event_consumer." + subscription, "task_consumer." + task, queues.Events},
	} {
		for {
			s := active.status()
			if !s.Ready && s.Dependencies[phase.denied].failed && s.Dependencies[phase.allowed].Reason == "waiting for other active consumers" {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("partial %s permission: %+v", phase.kind, s)
			}
			time.Sleep(10 * time.Millisecond)
		}
		peer, err := phase.open(ctx, phase.id)
		if err != nil {
			t.Fatal(err)
		}
		take, end := context.WithTimeout(ctx, 2*time.Second)
		d, err := peer.Next(take)
		end()
		if err != nil || d.ID != "held-"+phase.kind {
			_ = peer.Close()
			t.Fatalf("healthy peer failed to receive original %s: %q, %v", phase.kind, d.ID, err)
		}
		if err := d.Ack(); err != nil {
			t.Fatal(err)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("partial %s permission: healthy peer recovered %s while restricted worker stayed unready", phase.kind, d.ID)
		mark(phase.kind + "-released")
	}
	select {
	case value := <-handled:
		t.Fatalf("restricted worker executed a handler: %s", value)
	default:
	}
	publishPair("fixture")
	awaitReady(active) // The external broker operator grants read permission.
	for range 2 {
		select {
		case value := <-handled:
			if value != "North" {
				stop()
				t.Fatal(value)
			}
		case <-ctx.Done():
			stop()
			t.Fatal("worker did not execute both registered handlers")
		}
	}
	for {
		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"task_id":"fixture-task"`) && strings.Contains(string(data), `"message_id":"fixture-event"`) {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("missing worker acknowledgements: %s", data)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := ch.QueueDelete("things.task."+task, false, false, false); err != nil {
		t.Fatal(err)
	}
	for {
		s := active.status()
		if !s.Ready && strings.Contains(s.Dependencies["rabbitmq_amqp"].Reason, "things.task."+task) {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("missing active queue not reported: %+v", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := queues.DeclareTask(ctx, task, policy); err != nil {
		t.Fatal(err)
	}
	for !active.status().Ready {
		if ctx.Err() != nil {
			t.Fatalf("queue restoration: %+v", active.status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	for _, name := range []string{"things.task." + task, "things.sub." + subscription} {
		// The quorum leader publishes its consumer count after channel closure.
		for {
			state, err := ch.QueueInspect(name)
			if err != nil {
				t.Fatal(err)
			}
			if state.Messages == 0 && state.Consumers == 0 {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("drained queue %s: %+v", name, state)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Log("module disabled or broker read denied: 2 retained, 0 consumers; read granted: ready, task and event acknowledged; missing queue: unready, restored: ready; drained: 0 queued, 0 consumers")
	t.Run("retained-event-upgrade", func(t *testing.T) {
		const newEvent, newID = "labels.removed", "example.removals"
		publish := func(key, id string) {
			t.Helper()
			if err := queues.Publish(ctx, key, messaging.Message{ID: id, Body: []byte("P01")}); err != nil {
				t.Fatal(err)
			}
		}
		publish(event, "before-upgrade")
		if err := ch.QueueUnbind("things.sub."+subscription, event, "things.events", nil); err != nil {
			t.Fatal(err)
		}
		mods := exampleAssembly(func(value string) { handled <- "new " + value })
		next := &mods[len(mods)-1]
		next.Version = "2"
		next.Subscriptions[0].Event = newEvent
		conflict := mustAssemble(t, mods)
		if n, err := conflict.Migrate(ctx, db); n != 0 || err == nil || !strings.Contains(err.Error(), subscription) || !strings.Contains(err.Error(), event) {
			t.Fatalf("reused subscription applied=%d: %v", n, err)
		}
		if state, err := ch.QueueInspect("things.sub." + subscription); err != nil || state.Messages != 1 || state.Consumers != 0 {
			t.Fatalf("retained before-upgrade message: %+v %v", state, err)
		}
		// Simulate a previously published incompatible edition receiving the
		// actual old delivery. It must release it for the original consumer.
		legacy := newRole("worker", slog.Default())
		legacy.index.Store(conflict.Compiled(conditions))
		peer, err := queues.Events(ctx, subscription)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		msg, err := peer.Next(ctx)
		if err != nil || msg.ID != "before-upgrade" || msg.RoutingKey != event {
			t.Fatalf("retained event %s key %s: %v", msg.ID, msg.RoutingKey, err)
		}
		if err := legacy.dispatch(ctx, registry.WorkerBinding{ID: subscription, Event: newEvent}, msg); !errors.Is(err, errEventMismatch) {
			t.Fatalf("unexpected dispatch: %v", err)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
		next.Subscriptions[0].ID = newID
		corrected := mustAssemble(t, mods)
		if n, err := corrected.Migrate(ctx, db); n != 0 || err != nil {
			t.Fatalf("new subscription identity applied=%d: %v", n, err)
		}
		if err := queues.Bind(ctx, newID, newEvent); err != nil {
			t.Fatal(err)
		}
		publish(newEvent, "after-upgrade")
		for _, stage := range []struct {
			edition  *registry.Assembly
			want, id string
		}{{assembly, "North", subscription}, {corrected, "new North", newID}} {
			worker, stop := start(stage.edition, conditions)
			awaitReady(worker)
			select {
			case got := <-handled:
				if got != stage.want {
					t.Fatalf("handler got %q, want %q", got, stage.want)
				}
			case <-ctx.Done():
				t.Fatal("retained event did not reach its own handler")
			}
			stop()
			if state, err := ch.QueueInspect("things.sub." + stage.id); err != nil || state.Messages != 0 {
				t.Fatalf("queue %s after acknowledgment: %+v %v", stage.id, state, err)
			}
		}
	})
}
