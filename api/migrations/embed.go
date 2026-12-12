// Package migrations embeds the goose SQL migrations so the migrate command
// carries them inside its binary.
package migrations

import "embed"

// FS holds every numbered SQL migration in this directory.
//
//go:embed *.sql
var FS embed.FS
