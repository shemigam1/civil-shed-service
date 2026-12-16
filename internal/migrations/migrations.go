// Package migrations embeds the goose SQL migrations so the binary can apply
// them on startup (DB_AUTOMIGRATE) without the files on disk.
//
// Create a new one with: make migrations/new name=create_users
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
