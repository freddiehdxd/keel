module github.com/freddiehdxd/keel-starter

go 1.27.0

toolchain go1.27.5

require (
	github.com/a-h/templ v0.3.1118
	github.com/freddiehdxd/keel v0.0.0
	github.com/go-chi/chi/v5 v5.5.0
	github.com/jackc/pgx/v5 v5.11.0
)

require (
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

// The example site lives inside the Keel repo until phase 10. This line is
// removed when it becomes the keel-starter repository.
replace github.com/freddiehdxd/keel => ../
