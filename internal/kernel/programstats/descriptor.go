// Package programstats owns the program-stats module.
package programstats

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.Descriptor{ID: "program-stats", Version: "1", Required: true, Schema: "program_stats", Migrations: migrations, Dependencies: []string{module.BaseID}}
}
