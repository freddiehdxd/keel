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
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	github.com/redis/go-redis/v9 v9.24.1 // indirect
	github.com/shopspring/decimal v1.5.0 // indirect
	github.com/stripe/stripe-go/v87 v87.3.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

// The example site lives inside the Keel repo until phase 10. This line is
// removed when it becomes the keel-starter repository.
replace github.com/freddiehdxd/keel => ../
