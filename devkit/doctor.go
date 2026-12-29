package devkit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ensureEnvFile creates .env from .env.example when .env is missing. It
// reports whether it created the file.
func (r *runner) ensureEnvFile() (bool, error) {
	envPath := filepath.Join(r.dir, ".env")
	if _, err := os.Stat(envPath); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	example, err := os.ReadFile(filepath.Join(r.dir, ".env.example"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// 0600: the file will hold secrets.
	return true, os.WriteFile(envPath, example, 0o600)
}

// cmdDoctor checks that this machine can run the site and prints the fix for
// each problem. It returns an error if anything is wrong.
func (r *runner) cmdDoctor(ctx context.Context) error {
	problems := 0
	ok := func(format string, args ...any) { fmt.Fprintf(r.stdout, "  ok    "+format+"\n", args...) }
	bad := func(what, fix string) {
		problems++
		fmt.Fprintf(r.stdout, "  FIX   %s\n        %s\n", what, fix)
	}

	// Go.
	if out, err := exec.CommandContext(ctx, "go", "version").Output(); err != nil {
		bad("the go command did not run", "install Go from https://go.dev/dl/")
	} else {
		ok("%s", strings.TrimSpace(string(out)))
	}

	// Settings file.
	if created, err := r.ensureEnvFile(); err != nil {
		bad(".env could not be read: "+err.Error(), "check the file's permissions")
	} else if created {
		bad(".env did not exist, so it was created from .env.example", "open .env and set DATABASE_URL")
	} else if _, err := os.Stat(filepath.Join(r.dir, ".env")); err != nil {
		bad(".env is missing and there is no .env.example to copy", "create .env with DATABASE_URL")
	} else {
		ok(".env exists")
	}

	// Postgres: first the network, then a real login through the server.
	dotenv, err := loadEnvFile(r.dir)
	if err != nil {
		bad(err.Error(), "fix the line named above in .env")
		dotenv = map[string]string{}
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = dotenv["DATABASE_URL"]
	}
	switch {
	case dbURL == "":
		bad("DATABASE_URL is not set", "set it in .env, for example postgres://USER:PASSWORD@127.0.0.1:5432/DBNAME?sslmode=disable")
	default:
		host, dbName, parseErr := postgresAddr(dbURL)
		if parseErr != nil {
			bad("DATABASE_URL is not a postgres:// URL", "use the form postgres://USER:PASSWORD@127.0.0.1:5432/DBNAME?sslmode=disable")
			break
		}
		conn, dialErr := net.DialTimeout("tcp", host, 3*time.Second)
		if dialErr != nil {
			bad("nothing is listening at "+host, "start Postgres, or correct the host and port in DATABASE_URL")
			break
		}
		_ = conn.Close()
		ok("Postgres is listening at %s", host)
		if err := r.serverCommand(ctx, "check"); err != nil {
			bad("the site could not use the database (see the message above)",
				fmt.Sprintf("if the database %q does not exist, create it: createdb -h HOST -p PORT -U USER %s. Otherwise check the user and password in DATABASE_URL", dbName, dbName))
		} else {
			ok("the site can log in to database %q", dbName)
		}
	}

	// Tools.
	if _, err := EnsureTailwind(ctx); err != nil {
		bad("Tailwind v"+TailwindVersion+" is not available: "+err.Error(), "check the internet connection and run this command again")
	} else {
		ok("Tailwind v%s is installed and matches its checksum", TailwindVersion)
	}
	if err := r.checkTempl(ctx); err != nil {
		bad(err.Error(), "run: go run ./cmd/dev generate")
	} else {
		ok("generated templ code matches the templ version in go.mod")
	}

	if problems > 0 {
		return fmt.Errorf("%d problem(s) found", problems)
	}
	fmt.Fprintln(r.stdout, "\nEverything is ready. Start the site with: go run ./cmd/dev run")
	return nil
}

// postgresAddr returns the host:port and database name from a Postgres URL.
// It never returns any part of the URL in an error.
func postgresAddr(raw string) (hostPort, database string, err error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return "", "", errors.New("not a postgres URL")
	}
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	return net.JoinHostPort(u.Hostname(), port), strings.TrimPrefix(u.Path, "/"), nil
}
