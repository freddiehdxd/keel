# Contributing to Keel

For a suspected vulnerability, follow [the private reporting instructions](SECURITY.md#reporting-a-problem).
For other bugs, include a small reproduction, the Keel version, operating
system and Go version. For a new feature, explain the use case and how a
site would use it.

## Run the project

Use the Go toolchain in `go.mod`, PostgreSQL and Redis. Follow the
[example setup](README.md#run-the-example-site-on-windows) and set
`KEEL_TEST_DATABASE_URL` and `KEEL_TEST_REDIS_URL` in `example/.env`.
Use local test services. The Postgres test role needs permission to create
temporary databases. Keep settings, dumps and credentials out of commits.

## Test changes

Run the library and starter checks from the repository root. Each test
command runs vet and tests with both production and development builds.

```sh
go run ./cmd/dev test
cd example
go run ./cmd/dev test
cd ..
```

To match the Linux checks, install Chrome or Chromium, FFmpeg with ffprobe,
and PostgreSQL client tools including pg_dump and pg_restore. Set
`KEEL_TEST_REQUIRE=postgres,redis,browser,ffmpeg,pgdump` in your shell.
The optional Stripe and R2 checks need dedicated test credentials.

## Prepare a pull request

- Keep the change focused. Explain the observed behavior and include a
  regression test for a fix.
- Run `gofmt` on changed Go files. Edit `.templ` sources and run
  `go run ./cmd/dev generate` from the root. Include generated Go sources.
- Add a new numbered SQL file for schema changes. Leave applied files intact.
  Check both a fresh database and an upgrade.
- Discuss new direct dependencies and update [DEPENDENCIES.md](DEPENDENCIES.md).
- Document changes that affect sites in [CHANGELOG.md](CHANGELOG.md).
  Mention the checks you ran and any you skipped.

Keel and the starter use the [MIT License](LICENSE).
