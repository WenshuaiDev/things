// Package datalink owns the data-link module.
package datalink

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.Descriptor{ID: "data-link", Version: "1", Required: true, Schema: "data_link", Migrations: migrations, Dependencies: []string{module.BaseID}}
}
