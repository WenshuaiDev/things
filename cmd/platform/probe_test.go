package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/WenshuaiDev/things/internal/kernel/registry"
)

// A listening middleware port can accept a socket and stall before authentication.
// SIGTERM must still cancel each real driver during that handshake.
func TestRoleProbeCancelsDuringHandshake(t *testing.T) {
	for _, test := range []struct{ role, dependency string }{
		{"api", "postgres"}, {"pipeline", "clickhouse"}, {"pipeline", "rabbitmq_stream"},
		{"worker", "rabbitmq_amqp"}, {"worker", "valkey"},
	} {
		t.Run(test.dependency, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			address := listener.Addr().String()
			options := startOptions{settings: settings{
				"postgres_dsn":        "postgresql://user:secret@" + address + "/things?sslmode=disable",
				"clickhouse_dsn":      "clickhouse://user:secret@" + address + "/things",
				"rabbitmq_stream_url": "rabbitmq-stream://user:secret@" + address + "/things",
				"rabbitmq_amqp_url":   "amqp://user:secret@" + address + "/things",
				"valkey_url":          "valkey://:secret@" + address,
			}}
			r := newRole(test.role, slog.New(slog.NewTextHandler(io.Discard, nil)))
			p := processes{roles: []*role{r}}
			defer p.close()
			if err := r.configure(options, mustAssemble(t, releaseModules()), registry.Conditions{}); err != nil {
				t.Fatal(err)
			}
			for _, d := range r.checks {
				if d.name != test.dependency {
					continue
				}
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- d.check(ctx) }()
				listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
				conn, err := listener.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				// Make sure cancellation occurs after the driver has started its handshake.
				if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, err := conn.Read(make([]byte, 16)); err != nil {
					t.Fatal(err)
				}
				cancel()
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("silent peer passed readiness")
					}
				case <-time.After(time.Second):
					conn.Close()
					<-done
					t.Fatal("cancelled probe held its socket past the shutdown deadline")
				}
				return
			}
			t.Fatal("missing dependency")
		})
	}
}
