// Package example declares the optional module used by the test assembly.
package example

import (
	"context"
	"embed"

	contract "github.com/WenshuaiDev/things/api/gen/go/things/contract/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/modules/example/service"
	"github.com/WenshuaiDev/things/internal/modules/example/testapi"
)

//go:embed module.json migrations/*.sql
var migrations embed.FS

const ID = "example"

type lookup struct {
	testapi.UnimplementedExampleServiceServer
	service service.Service
}

func (l *lookup) Lookup(_ context.Context, req *testapi.LabelRequest) (*testapi.LabelReply, error) {
	name, err := l.service.Name(req.GetCode())
	if err != nil {
		return nil, err
	}
	return &testapi.LabelReply{Name: name}, nil
}

// The caller supplies the labels and the destination for processed results.
func Descriptor(labels service.Service, record func(string)) module.Descriptor {
	handle := func(_ context.Context, code []byte) error {
		name, err := labels.Name(string(code))
		if err != nil {
			return err
		}
		record(name)
		return nil
	}
	const category = contract.OperationCategory_OPERATION_CATEGORY_OPTIONAL_MODULE
	d := module.MustLoad(migrations)
	d.Runtimes = []string{"example-runner"}
	d.Services = []module.Service{module.Bind[testapi.ExampleServiceHTTPServer](&testapi.ExampleService_ServiceDesc, testapi.RegisterExampleServiceHTTPServer, &lookup{service: labels})}
	d.Tasks = []module.Task{{ID: "example.lookup", Category: category, Handle: handle}}
	d.Subscriptions = []module.Subscription{{ID: "example.labels", Event: "labels.changed", Category: category, Handle: handle}}
	d.Permissions = []string{"example.read"}
	d.Contributions = []module.Contribution{{ID: "example.labels", Version: "1", Slot: "ui.menu", Title: "Labels", Order: 10, Permission: "example.read"}}
	return d
}
