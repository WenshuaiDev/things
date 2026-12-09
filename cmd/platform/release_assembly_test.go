package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	health "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func mustAssemble(t *testing.T, descriptors []module.Descriptor) *registry.Assembly {
	t.Helper()
	a, err := registry.New(descriptors...)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

type clients struct {
	base string
	rpc  *grpc.ClientConn
}

func serveIndex(t *testing.T, index *registry.Registry) clients {
	t.Helper()
	r := newRole("api", slog.Default())
	r.index.Store(index)
	h, g := apiServers("127.0.0.1:0", "127.0.0.1:0", index, r, false)
	httpServer := httptest.NewServer(h)
	t.Cleanup(httpServer.Close)
	endpoint, err := g.Endpoint()
	if err != nil {
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- g.Start(context.Background()) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := g.Stop(ctx); err != nil {
			t.Error(err)
		}
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	})
	conn, err := grpc.NewClient(endpoint.Host, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return clients{httpServer.URL, conn}
}

func request(t *testing.T, url, method string, want int) []byte {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		t.Fatalf("%s %s: status=%d want=%d body=%s err=%v", method, url, res.StatusCode, want, b, err)
	}
	return b
}

func checkRelease(t *testing.T, index *registry.Registry) {
	t.Helper()
	report := index.Report("")
	var ids []string
	for _, s := range report.Modules {
		ids = append(ids, s.ID)
		if !s.Required {
			t.Fatalf("unexpected optional module %+v", s)
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"basic-alarm", "data-link", "platform-base", "program-stats", "project-registry"}) || len(report.Contributions) != 0 {
		t.Fatalf("release report %+v", report)
	}
	c := serveIndex(t, index)
	reply, err := health.NewHealthClient(c.rpc).Check(t.Context(), &health.HealthCheckRequest{})
	if err != nil || reply.GetStatus() != health.HealthCheckResponse_SERVING {
		t.Fatalf("transport health: %v, %v", reply, err)
	}
	request(t, c.base+"/test/v1/labels/P01", "GET", 404)
	err = c.rpc.Invoke(t.Context(), "/things.test.v1.ExampleService/Lookup", &emptypb.Empty{}, &emptypb.Empty{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("missing gRPC service: %v", err)
	}
	request(t, c.base+"/api/ui/v1/platform/version", "GET", 200)
	if _, err := platformv1.NewVersionServiceClient(c.rpc).GetVersion(t.Context(), &platformv1.GetVersionRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := index.RunTask(t.Context(), "example.lookup", nil); err == nil || len(index.Subscribers("labels.changed")) != 0 {
		t.Fatal("example present in release")
	}
}

func TestReleaseAssembly(t *testing.T) {
	checkRelease(t, mustAssemble(t, releaseModules()).Compiled(registry.Conditions{}))
}

func TestInvalidModuleDependencies(t *testing.T) {
	cases := []struct {
		name      string
		change    func([]module.Descriptor) []module.Descriptor
		fragments []string
	}{
		{"missing bootstrap", func(m []module.Descriptor) []module.Descriptor { return m[1:] }, []string{"platform-base", "present"}},
		{"optional bootstrap", func(m []module.Descriptor) []module.Descriptor { m[0].Required = false; return m }, []string{"platform-base", "required"}},
		{"bootstrap cycle", func(m []module.Descriptor) []module.Descriptor { m[0].Dependencies = []string{m[1].ID}; return m }, []string{"cycle", "platform-base -> project-registry -> platform-base"}},
		{"duplicate module", func(m []module.Descriptor) []module.Descriptor { return append(m, m[1]) }, []string{"duplicate", "project-registry", "manifest[1]", "manifest[6]"}},
		{"unknown dependency", func(m []module.Descriptor) []module.Descriptor { m[5].Dependencies = []string{"absent"}; return m }, []string{"example", "dependencies[0]", "unknown module", "absent"}},
		{"cycle", func(m []module.Descriptor) []module.Descriptor {
			m[1].Dependencies = []string{m[2].ID}
			m[2].Dependencies = []string{m[1].ID}
			return m
		}, []string{"cycle", "data-link -> project-registry -> data-link"}},
		{"required depends on optional", func(m []module.Descriptor) []module.Descriptor { m[1].Dependencies = []string{"example"}; return m }, []string{"project-registry", "required", "example"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := registry.New(tc.change(append(releaseModules(), module.Descriptor{ID: "example", Version: "1"}))...)
			if err == nil {
				t.Fatal("invalid assembly accepted")
			}
			for _, f := range tc.fragments {
				if !strings.Contains(err.Error(), f) {
					t.Fatalf("%v does not identify %s", err, f)
				}
			}
		})
	}
}
