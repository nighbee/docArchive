// Package migrations embeds the goose SQL migrations into the binary, so the
// offline bundle applies them on start without extra files.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
