// Package migrations embeds Forge's SQL schema migrations.
//
// Files are named NNNN_description.sql and applied in order, each in its own
// transaction. Never edit a migration that has been released; add a new one.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
