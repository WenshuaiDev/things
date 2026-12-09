//go:build postgres_integration

package main

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	v1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	health "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestRoleRPC(t *testing.T) {
	phase := os.Getenv("THINGS_TEST_ROLE_RPC")
	if phase == "" {
		t.Skip("runs in ./dev test-roles against the packaged API")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := grpc.NewClient("api:9000", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	want := health.HealthCheckResponse_NOT_SERVING
	if phase == "ready" {
		want = health.HealthCheckResponse_SERVING
	}
	h, err := health.NewHealthClient(conn).Check(ctx, &health.HealthCheckRequest{}, grpc.WaitForReady(true))
	if err != nil || h.GetStatus() != want {
		t.Fatalf("gRPC health %v: %v", h, err)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "x-request-id", "rpc-13", "x-raw-record-id", "rpc-raw")
	var reply metadata.MD
	version, err := v1.NewVersionServiceClient(conn).GetVersion(ctx, &v1.GetVersionRequest{}, grpc.Header(&reply))
	if phase == "ready" {
		if err != nil || version.GetCommit() == "" || !slices.Contains(reply.Get("x-request-id"), "rpc-13") {
			t.Fatalf("version %v headers=%v: %v", version, reply, err)
		}
	} else if status.Code(err) != codes.Unavailable {
		t.Fatalf("waiting API accepted request: %v", err)
	}
	t.Logf("phase=%s health=%s version=%s", phase, h.GetStatus(), status.Code(err))
}
