package ops

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// fakeToolEnv, when set in a child's environment, makes this test binary
// stand in for pg_dump: it writes what it was started with to the file the
// variable names, repeats the password on its error output the way a badly
// behaved tool might, and fails.
const fakeToolEnv = "KEEL_OPS_FAKE_TOOL_REPORT"

// fakeToolReport is what the stand-in tool writes down.
type fakeToolReport struct {
	Args       []string
	PGPassword string
	PGHost     string
	PGUser     string
	PGDatabase string
}

func TestMain(m *testing.M) {
	if path := os.Getenv(fakeToolEnv); path != "" {
		rep := fakeToolReport{
			Args:       os.Args[1:],
			PGPassword: os.Getenv("PGPASSWORD"),
			PGHost:     os.Getenv("PGHOST"),
			PGUser:     os.Getenv("PGUSER"),
			PGDatabase: os.Getenv("PGDATABASE"),
		}
		data, _ := json.Marshal(rep)
		_ = os.WriteFile(path, data, 0o600)
		fmt.Fprintf(os.Stderr, "fake tool: connection failed for password %q\nsecond line\n", rep.PGPassword)
		os.Exit(3)
	}
	os.Exit(m.Run())
}
