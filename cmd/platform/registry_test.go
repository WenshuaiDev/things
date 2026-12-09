//go:build !things_required

package main

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	platformv1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"github.com/WenshuaiDev/things/internal/modules/example"
	"github.com/WenshuaiDev/things/internal/modules/example/data"
	"github.com/WenshuaiDev/things/internal/modules/example/service"
	"github.com/WenshuaiDev/things/internal/modules/example/testapi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type recovery struct {
	testapi.UnimplementedRecoveryServiceServer
	calls atomic.Int32
}

func (r *recovery) handled() (*emptypb.Empty, error)                              { r.calls.Add(1); return &emptypb.Empty{}, nil }
func (r *recovery) Apply(context.Context, *emptypb.Empty) (*emptypb.Empty, error) { return r.handled() }
func (r *recovery) Import(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
	return r.handled()
}
func (r *recovery) Login(context.Context, *emptypb.Empty) (*emptypb.Empty, error) { return r.handled() }
func (r *recovery) Configure(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
	return r.handled()
}

func exampleAssembly(record func(string)) []module.Descriptor {
	descriptors := releaseModules()
	// The dependency exists in both editions. Only the test edition needs a runtime.
	for i := range descriptors {
		if descriptors[i].ID == "project-registry" {
			descriptors[i].Runtimes = []string{"catalog-runtime"}
			descriptors[i].Version = "test-1"
		}
	}
	d := example.Descriptor(service.Service{Labels: data.Labels{"P01": "North"}}, record)
	d.Dependencies = append(d.Dependencies, "project-registry")
	return append(descriptors, d)
}

func TestRegistryConditions(t *testing.T) {
	var handled atomic.Int32
	modules := exampleAssembly(func(value string) {
		if value != "North" {
			t.Errorf("lookup=%q", value)
		}
		handled.Add(1)
	})
	index := mustAssemble(t, modules).Compiled(registry.Conditions{})
	checkConditions(t, index, &handled)
}

func checkConditions(t *testing.T, index *registry.Registry, handled *atomic.Int32) {
	t.Helper()
	clients := serveIndex(t, index)
	rpc := testapi.NewExampleServiceClient(clients.rpc)
	for _, tc := range []struct {
		name                          string
		licensed, dependency, runtime bool
		missing                       []string
	}{
		{"active", true, true, true, nil}, {"unauthorized", false, true, true, []string{"license:example"}},
		{"dependency", true, false, true, []string{"dependency:project-registry"}},
		{"runtime", true, true, false, []string{"runtime:example-runner"}},
		{"all-missing", false, false, false, []string{"license:example", "dependency:project-registry", "runtime:example-runner"}},
		{"restored", true, true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := registry.Conditions{ValidLicense: true, Granted: map[string]bool{example.ID: tc.licensed}, Ready: map[string]bool{"catalog-runtime": tc.dependency, "example-runner": tc.runtime}}
			index.Refresh(c)
			report := index.Report("ui.menu")
			var state registry.State
			for _, s := range report.Modules {
				if s.ID == example.ID {
					state = s
				}
			}
			active := tc.licensed && tc.dependency && tc.runtime
			if report.Degraded || state.ID != example.ID || state.Authorized != tc.licensed || state.DependenciesMet != tc.dependency || state.EnvironmentReady != tc.runtime || state.Active != active || !slices.Equal(state.Missing, tc.missing) {
				t.Fatalf("state %+v", state)
			}
			httpCode := 403
			grpcCode := codes.PermissionDenied
			if active {
				httpCode = 200
				grpcCode = codes.OK
			}
			httpBody := request(t, clients.base+"/test/v1/labels/P01", "GET", httpCode)
			value, err := rpc.Lookup(t.Context(), &testapi.LabelRequest{Code: "P01"})
			if status.Code(err) != grpcCode {
				t.Fatalf("gRPC %v want %s", err, grpcCode)
			}
			if active {
				var got struct{ Name string }
				if err := json.Unmarshal(httpBody, &got); err != nil || got.Name != "North" || value.GetName() != "North" {
					t.Fatalf("lookup HTTP=%s gRPC=%v", httpBody, value)
				}
			}
			before := handled.Load()
			taskErr := index.RunTask(t.Context(), "example.lookup", []byte("P01"))
			afterTask := handled.Load()
			subscribers := index.Subscribers("labels.changed")
			eventErr := index.Deliver(t.Context(), "example.labels", "labels.changed", []byte("P01"))
			delta := int32(0)
			if active {
				delta = 1
			}
			if (taskErr == nil) != active || (eventErr == nil) != active || afterTask-before != delta || handled.Load()-afterTask != delta {
				t.Fatalf("task=%v event=%v calls=%d", taskErr, eventErr, handled.Load()-before)
			}
			if len(subscribers) != int(delta) || len(report.Contributions) != int(delta) || len(index.Report("other.slot").Contributions) != 0 {
				t.Fatalf("subscriptions=%v contributions=%v", subscribers, report.Contributions)
			}
			if active && (subscribers[0] != "example.labels" || report.Contributions[0].Module != example.ID || report.Contributions[0].Permission != "example.read") {
				t.Fatalf("unexpected active entries: %+v %+v", subscribers, report.Contributions)
			}
			request(t, clients.base+"/api/ui/v1/platform/version", "GET", 200)
			if _, err := platformv1.NewVersionServiceClient(clients.rpc).GetVersion(t.Context(), &platformv1.GetVersionRequest{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDegradedRecovery(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	handlers := &recovery{}
	modules[0].Services = append(modules[0].Services, module.Bind[testapi.RecoveryServiceHTTPServer](&testapi.RecoveryService_ServiceDesc, testapi.RegisterRecoveryServiceHTTPServer, handlers))
	index := mustAssemble(t, modules).Compiled(registry.Conditions{Granted: map[string]bool{example.ID: true}, Ready: map[string]bool{"example-runner": true, "catalog-runtime": true}})
	if !index.Report("").Degraded {
		t.Fatal("invalid license did not degrade instance")
	}
	c := serveIndex(t, index)
	for _, path := range []string{"/test/v1/license/apply", "/test/v1/license/import", "/test/v1/login"} {
		request(t, c.base+path, "POST", 200)
	}
	request(t, c.base+"/test/v1/configure", "POST", 403)
	request(t, c.base+"/test/v1/labels/P01", "GET", 403)
	request(t, c.base+"/api/ui/v1/platform/version", "GET", 200)
	rpc := testapi.NewRecoveryServiceClient(c.rpc)
	for _, call := range []func(context.Context, *emptypb.Empty, ...grpc.CallOption) (*emptypb.Empty, error){rpc.Apply, rpc.Import, rpc.Login} {
		if _, err := call(t.Context(), &emptypb.Empty{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rpc.Configure(t.Context(), &emptypb.Empty{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("degraded gRPC configuration: %v", err)
	}
	if handlers.calls.Load() != 6 {
		t.Fatalf("executed %d recovery handlers", handlers.calls.Load())
	}
}

type internalProbe struct {
	testapi.UnimplementedInternalProbeServer
	calls atomic.Int32
}

func (p *internalProbe) Check(context.Context, *emptypb.Empty) (*emptypb.Empty, error) {
	p.calls.Add(1)
	return &emptypb.Empty{}, nil
}

func TestGRPCOnlyService(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	p := &internalProbe{}
	i := len(modules) - 1
	modules[i].Services = append(modules[i].Services, module.Bind(&testapi.InternalProbe_ServiceDesc, nil, p))
	index := mustAssemble(t, modules).Compiled(registry.Conditions{})
	c := serveIndex(t, index)
	rpc := testapi.NewInternalProbeClient(c.rpc)
	if _, err := rpc.Check(t.Context(), &emptypb.Empty{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unavailable gRPC-only module: %v", err)
	}
	index.Refresh(registry.Conditions{ValidLicense: true, Granted: map[string]bool{example.ID: true}, Ready: map[string]bool{"catalog-runtime": true, "example-runner": true}})
	if _, err := rpc.Check(t.Context(), &emptypb.Empty{}); err != nil || p.calls.Load() != 1 {
		t.Fatalf("gRPC-only method: %v, calls=%d", err, p.calls.Load())
	}
	request(t, c.base+"/things.test.v1.InternalProbe/Check", "POST", 404)
}
