package main

import (
	"github.com/WenshuaiDev/things/internal/kernel/basicalarm"
	"github.com/WenshuaiDev/things/internal/kernel/datalink"
	"github.com/WenshuaiDev/things/internal/kernel/module"
	"github.com/WenshuaiDev/things/internal/kernel/platform"
	"github.com/WenshuaiDev/things/internal/kernel/programstats"
	"github.com/WenshuaiDev/things/internal/kernel/projectregistry"
)

// The release executable imports only these modules. Test assemblies are built in test files.
func releaseModules() []module.Descriptor {
	return []module.Descriptor{platform.Descriptor(), projectregistry.Descriptor(), datalink.Descriptor(), basicalarm.Descriptor(), programstats.Descriptor()}
}
