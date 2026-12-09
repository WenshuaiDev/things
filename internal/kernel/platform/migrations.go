// Package platform owns the platform module's database schema.
package platform

import "embed"

//go:embed module.json migrations/*.sql
var files embed.FS
