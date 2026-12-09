//go:build postgres_integration && !things_required

package main

import (
	"context"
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
	if err := queues.DeclareTask(ctx, task, policy); err != nil {
		t.Fatal(err)
	}
	if err := queues.Bind(ctx, subscription, event); err != nil {
		t.Fatal(err)
	}
	handled := make(chan string, 4)
	assembly := mustAssemble(t, exampleAssembly(func(value string) { handled <- value }))
	if _, err := assembly.Migrations().Apply(ctx, db.SQL()); err != nil {
		t.Fatal(err)
	}
	if err := assembly.Install(ctx, db); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "worker.log")
	f, err := os.Create(logFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	start := func(conditions registry.Conditions) (*role, func()) {
		t.Helper()
		r := newRole("worker", slog.New(slog.NewJSONHandler(f, nil)))
		if err := r.configure(o, assembly, conditions); err != nil {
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
	disabled, stop := start(registry.Conditions{})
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
	active, stop := start(registry.Conditions{ValidLicense: true, Granted: map[string]bool{"example": true}, Ready: map[string]bool{"example-runner": true, "catalog-runtime": true}})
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
}
