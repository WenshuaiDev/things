// Package projectregistry owns the project-registry module.
package projectregistry

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.Descriptor{ID: "project-registry", Version: "1", Required: true, Schema: "project_registry", Migrations: migrations, Dependencies: []string{module.BaseID}}
}
