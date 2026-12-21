package migrations

import "embed"

// FS embeds the SQL migration files for clean single-binary deployment.
//
//go:embed *.sql
var FS embed.FS
