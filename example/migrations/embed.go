// Package migrations holds this site's SQL migrations. Files are named
// NNNN_name.sql and are applied in number order. Applied files are permanent:
// to change the schema, add a new file.
package migrations

import "embed"

// FS holds the migration files, embedded in the binary.
//
//go:embed *.sql
var FS embed.FS
