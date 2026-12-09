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
	"google.golang.org/protobuf/types/known/emptypb"
)

type summaryService struct {
	testapi.UnimplementedSummaryServer
}

func (summaryService) Latest(context.Context, *emptypb.Empty) (*testapi.LabelReply, error) {
	return &testapi.LabelReply{Name: "required summary"}, nil
}

func TestLiteralRouteOwnership(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	for i, d := range modules {
		if d.ID == "program-stats" {
			modules[i].Services = append(d.Services, module.Bind[testapi.SummaryHTTPServer](
				&testapi.Summary_ServiceDesc, testapi.RegisterSummaryHTTPServer, summaryService{}))
		}
	}
	core := mustAssemble(t, modules[:len(modules)-1]).Compiled(registry.Conditions{})
	c := serveIndex(t, core)
	reply, err := testapi.NewSummaryClient(c.rpc).Latest(t.Context(), &emptypb.Empty{})
	if err != nil || reply.GetName() != "required summary" {
		t.Fatalf("required gRPC: %v %v", reply, err)
	}
	body := request(t, c.base+"/test/v1/labels/latest", "GET", 200)
	if !strings.Contains(string(body), reply.Name) {
		t.Fatalf("required HTTP: %s", body)
	}
	for range 2 {
		_, err := registry.New(modules...)
		for _, part := range []string{"ambiguous HTTP", "program-stats", "Summary/Latest GET /test/v1/labels/latest", "example", "ExampleService/Lookup GET /test/v1/labels/{code}"} {
			if err == nil || !strings.Contains(err.Error(), part) {
				t.Fatalf("missing %q in %v", part, err)
			}
		}
		slices.Reverse(modules)
	}
}

type siteSummary struct {
	testapi.UnimplementedSiteSummaryServer
}

func (siteSummary) Latest(_ context.Context, in *testapi.SiteLabelRequest) (*testapi.LabelReply, error) {
	return &testapi.LabelReply{Name: "required " + in.Site}, nil
}

func TestIntersectingHTTPTemplates(t *testing.T) {
	modules := exampleAssembly(func(string) {})
	for i, d := range modules {
		if d.ID == "program-stats" {
			modules[i].Services = append(d.Services, module.Bind[testapi.SiteSummaryHTTPServer](
				&testapi.SiteSummary_ServiceDesc, testapi.RegisterSiteSummaryHTTPServer, siteSummary{}))
		}
	}
	last := len(modules) - 1
	c := serveIndex(t, mustAssemble(t, modules[:last]).Compiled(registry.Conditions{}))
	body := request(t, c.base+"/test/v1/summaries/sites/north:latest", "GET", 200)
	if !strings.Contains(string(body), "required sites/north") {
		t.Fatalf("constrained capture: %s", body)
	}
	for _, tc := range []struct {
		site, path, required, optional string
		service                        module.Service
	}{
		{"labels", "/test/v1/labels/latest", "GET /test/v1/{site}/latest", "GET /test/v1/labels/{code}", modules[last].Services[0]},
		{"north", "/test/v1/sites/north/labels/latest", "GET /test/v1/sites/{site}/labels/latest", "GET /test/v1/sites/{site}/labels/{code}",
			module.Bind[testapi.SiteLabelsHTTPServer](&testapi.SiteLabels_ServiceDesc, testapi.RegisterSiteLabelsHTTPServer, &testapi.UnimplementedSiteLabelsServer{})},
	} {
		body := request(t, c.base+tc.path, "GET", 200)
		reply, err := testapi.NewSiteSummaryClient(c.rpc).Latest(t.Context(), &testapi.SiteLabelRequest{Site: tc.site})
		if err != nil || reply.GetName() != "required "+tc.site || !strings.Contains(string(body), reply.GetName()) {
			t.Fatalf("%s HTTP=%s gRPC=%v: %v", tc.path, body, reply, err)
		}
		modules[last].Services = []module.Service{tc.service}
		_, err = registry.New(modules...)
		for _, part := range []string{"ambiguous HTTP", "program-stats", "example", tc.required, tc.optional} {
			if err == nil || !strings.Contains(err.Error(), part) {
				t.Fatalf("missing %q in %v", part, err)
			}
		}
	}
}

func TestWorkerNameLengths(t *testing.T) {
	for _, field := range []string{"task", "subscription", "event"} {
		for _, size := range []int{96, 97} {
			modules := exampleAssembly(func(string) {})
			example := &modules[len(modules)-1]
			name := strings.Repeat("a", size)
			var location string
			switch field {
			case "task":
				example.Tasks[0].ID = name
				location = "example.tasks[0]"
			case "subscription":
				example.Subscriptions[0].ID = name
				location = "example.subscriptions[0]"
			case "event":
				example.Subscriptions[0].Event = name
				location = ".event"
			}
			_, err := registry.New(modules...)
			if size == 96 && err != nil || size == 97 && (err == nil || !strings.Contains(err.Error(), location) || !strings.Contains(err.Error(), name)) {
				t.Errorf("%s length %d: %v", field, size, err)
			}
		}
	}
}

func TestInvalidAssembly(t *testing.T) {
	cases := []struct {
		name      string
		change    func([]module.Descriptor) []module.Descriptor
		fragments []string
	}{
		{"task category", func(m []module.Descriptor) []module.Descriptor { m[5].Tasks[0].Category = 0; return m }, []string{"example.tasks[0]", "example.lookup", "category"}},
		{"untranslated generated capture", func(m []module.Descriptor) []module.Descriptor {
			m[5].Services = append(m[5].Services, module.Bind[testapi.MarkerHTTPServer](
				&testapi.Marker_ServiceDesc, testapi.RegisterMarkerHTTPServer, &testapi.UnimplementedMarkerServer{}))
			return m
		}, []string{"example.services", "Marker/Read", "GET /test/v1/markers/{x=fixed}", "expected GET /test/v1/markers/{x:fixed}"}},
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
