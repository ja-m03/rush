// Package db embeds the protected booking schema.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS
