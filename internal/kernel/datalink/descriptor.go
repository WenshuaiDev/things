// Package datalink owns the data-link module.
package datalink

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed module.json migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.MustLoad(migrations)
}
