//go:build !things_required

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
)

func TestInvalidAssembly(t *testing.T) {
	cases := []struct {
		name      string
		change    func([]module.Descriptor) []module.Descriptor
		fragments []string
	}{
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

func TestSharedEventSubscribers(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	modules[0].Subscriptions = []module.Subscription{{
		ID: "platform.labels", Event: "labels.changed", Category: contract.OperationCategory_OPERATION_CATEGORY_SYSTEM_MAINTENANCE,
		Handle: func(context.Context, []byte) error { return nil },
	}}
	index := mustAssemble(t, modules).Compiled(registry.Conditions{})
	if !slices.Equal(index.Subscribers("labels.changed"), []string{"platform.labels"}) {
		t.Fatal("inactive optional subscriber was registered")
	}
	index.Refresh(registry.Conditions{ValidLicense: true, Granted: map[string]bool{"example": true}, Ready: map[string]bool{"catalog-runtime": true, "example-runner": true}})
	if !slices.Equal(index.Subscribers("labels.changed"), []string{"example.labels", "platform.labels"}) {
		t.Fatal("one subscriber displaced the other")
	}
}
