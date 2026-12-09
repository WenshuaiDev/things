// Package basicalarm owns the basic-alarm module.
package basicalarm

import (
	"embed"
	"github.com/WenshuaiDev/things/internal/kernel/module"
)

//go:embed migrations/*.sql
var migrations embed.FS

func Descriptor() module.Descriptor {
	return module.Descriptor{ID: "basic-alarm", Version: "1", Required: true, Schema: "basic_alarm", Migrations: migrations, Dependencies: []string{module.BaseID}}
}
