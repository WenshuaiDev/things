// Package platform owns the platform module's database schema.
package platform

import "embed"

//go:embed migrations/*.sql
var files embed.FS
