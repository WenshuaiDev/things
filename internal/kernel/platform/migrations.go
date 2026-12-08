// Package platform owns the platform module's database schema.
package platform

import (
	"embed"

	"github.com/WenshuaiDev/things/internal/infra/postgres/migrate"
)

//go:embed migrations/*.sql
var files embed.FS

func Migrations() migrate.Module {
	return migrate.Module{ID: "platform-base", Schema: "platform", Files: files}
}
