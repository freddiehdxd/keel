// Package migrations holds this site's SQL migrations. Files are named
// NNNN_name.sql and are applied in number order: the first is
// 0001_something.sql. Applied files are permanent: to change the schema,
// add a new file.
package migrations

import "embed"

// FS holds the migration files, embedded in the binary. There are none yet;
// the pattern takes in this file as well, so that the package builds before
// the first one is added, and anything that is not a .sql file is ignored.
//
//go:embed *
var FS embed.FS
