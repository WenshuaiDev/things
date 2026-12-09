package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	contract "github.com/WenshuaiDev/things/api/gen/go/things/contract/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/registry"
	"github.com/WenshuaiDev/things/internal/modules/example/testapi"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestInvalidAssembly(t *testing.T) {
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
		{"task category", func(m []module.Descriptor) []module.Descriptor { m[5].Tasks[0].Category = 0; return m }, []string{"example.tasks[0]", "example.lookup", "category"}},
		{"equivalent HTTP routes", func(m []module.Descriptor) []module.Descriptor {
			alias := module.Bind[testapi.AliasServiceHTTPServer](&testapi.AliasService_ServiceDesc, testapi.RegisterAliasServiceHTTPServer, &testapi.UnimplementedAliasServiceServer{})
			m[5].Services = append(m[5].Services, alias)
			return m
		}, []string{"duplicate", "ExampleService/Lookup", "GET /test/v1/labels/{code}", "AliasService/Lookup", "GET /test/v1/labels/{name}"}},
		{"missing HTTP registration", func(m []module.Descriptor) []module.Descriptor {
			m[5].Services = []module.Service{module.Bind(&testapi.ExampleService_ServiceDesc, nil, &testapi.UnimplementedExampleServiceServer{})}
			return m
		}, []string{"ExampleService/Lookup", "missing registrar", "HTTP binding"}},
		{"duplicate operation", func(m []module.Descriptor) []module.Descriptor {
			m[5].Services = append(m[5].Services, m[0].Services...)
			return m
		}, []string{"duplicate", "VersionService/GetVersion", "platform-base", "example.services"}},
		{"contribution permission", func(m []module.Descriptor) []module.Descriptor {
			m[5].Contributions[0].Permission = "missing"
			return m
		}, []string{"example.contributions[0]", "undeclared permission"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := registry.New(tc.change(exampleAssembly(func(string) {}))...)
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

// Make the same malformed descriptor that a generator would emit after the
// operation_category option was accidentally removed from a new RPC.
func TestUnclassifiedRPC(t *testing.T) {
	const name = "things.invalid.Unclassified"
	if _, err := protoregistry.GlobalFiles.FindDescriptorByName(name); err != nil {
		file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
			Syntax: proto.String("proto3"), Name: proto.String("test/unclassified.proto"), Package: proto.String("things.invalid"),
			Dependency: []string{"google/protobuf/empty.proto"},
			Service:    []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("Unclassified"), Method: []*descriptorpb.MethodDescriptorProto{{Name: proto.String("Apply"), InputType: proto.String(".google.protobuf.Empty"), OutputType: proto.String(".google.protobuf.Empty")}}}},
		}, protoregistry.GlobalFiles)
		if err != nil {
			t.Fatal(err)
		}
		if err := protoregistry.GlobalFiles.RegisterFile(file); err != nil {
			t.Fatal(err)
		}
	}
	s := testapi.RecoveryService_ServiceDesc
	s.ServiceName = name
	m := releaseModules()
	m[0].Services = []module.Service{module.Bind[testapi.RecoveryServiceHTTPServer](&s, testapi.RegisterRecoveryServiceHTTPServer, &recovery{})}
	_, err := registry.New(m...)
	if err == nil || !strings.Contains(err.Error(), "/things.invalid.Unclassified/Apply: missing or invalid operation_category") {
		t.Fatalf("missing RPC category accepted: %v", err)
	}
}

func TestSharedEventAndDegradedTasks(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	hits := 0
	count := func(context.Context, []byte) error { hits++; return nil }
	for k, name := range contract.OperationCategory_name {
		if k == 0 {
			continue
		}
		key := strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(name, "OPERATION_CATEGORY_")), "_", "-")
		modules[0].Tasks = append(modules[0].Tasks, module.Task{ID: key, Category: contract.OperationCategory(k), Handle: count})
	}
	modules[0].Subscriptions = []module.Subscription{{ID: "platform.labels", Event: "labels.changed", Category: contract.OperationCategory_OPERATION_CATEGORY_SYSTEM_MAINTENANCE, Handle: count}}
	index := mustAssemble(t, modules).Compiled(registry.Conditions{})
	for _, id := range []string{"session", "read-only", "data-pipeline", "basic-alarm", "system-maintenance"} {
		if err := index.RunTask(t.Context(), id, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"configuration-change", "optional-module"} {
		if err := index.RunTask(t.Context(), id, nil); err == nil {
			t.Fatalf("%s executed", id)
		}
	}
	if hits != 5 || !slices.Equal(index.Subscribers("labels.changed"), []string{"platform.labels"}) {
		t.Fatal("degraded dispatch")
	}
	index.Refresh(registry.Conditions{ValidLicense: true, Granted: map[string]bool{"example": true}, Ready: map[string]bool{"catalog-runtime": true, "example-runner": true}})
	if !slices.Equal(index.Subscribers("labels.changed"), []string{"example.labels", "platform.labels"}) {
		t.Fatal("one subscriber displaced the other")
	}
}
