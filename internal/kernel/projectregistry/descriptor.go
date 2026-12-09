// Package projectregistry owns the project-registry module.
package projectregistry

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed module.json migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.MustLoad(migrations)
}
