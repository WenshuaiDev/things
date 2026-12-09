package platform

import (
	v1 "github.com/WenshuaiDev/things/api/gen/go/things/platform/v1"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/platform/service"
)

func Descriptor() module.Descriptor {
	return module.Descriptor{
		ID: module.BaseID, Required: true, Version: "1", Schema: "platform", Migrations: files,
		Services: []module.Service{module.Bind[v1.VersionServiceHTTPServer](&v1.VersionService_ServiceDesc, v1.RegisterVersionServiceHTTPServer, &service.VersionService{})},
	}
}
