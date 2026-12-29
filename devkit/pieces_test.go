package devkit

import (
	"strings"
	"testing"
)

func TestPiecesAreNamedWithCommas(t *testing.T) {
	for list, want := range map[string]string{
		"":               "no optional pieces",
		"admin":          "the pieces admin",
		"uploads, admin": "the pieces admin, uploads",
		"all":            "the pieces admin, api, cookies, payments, uploads",
		"payments,,api,": "the pieces api, payments",
		"all,admin":      "the pieces admin, api, cookies, payments, uploads",
	} {
		with, err := parsePieces(list)
		if err != nil || piecesText(with) != want {
			t.Errorf("--with %q gives %q, %v; want %q", list, piecesText(with), err, want)
		}
	}
	if _, err := parsePieces("admin,billing"); err == nil || !strings.Contains(err.Error(), "billing") || !strings.Contains(err.Error(), "payments") {
		t.Errorf("an unknown piece: %v", err)
	}
	for _, p := range starterPieces {
		if pieceAbout[p] == "" {
			t.Errorf("the piece %s is not described", p)
		}
	}
	for file, p := range pieceFiles {
		if _, err := parsePieces(p); err != nil {
			t.Errorf("%s is listed for a piece that does not exist: %v", file, err)
		}
	}
}

const markedGo = `package site

import (
	"context"
	"time"

	"example.com/keel/api"
	"example.com/keel/payments"
	"example.com/keel/payments/stripe"
	"example.com/keel/storage"
	"example.com/pgx/v5"
)

// App holds what the handlers need.
type App struct {
	Pool *pgx.Pool
	// keel:payments begin
	// Pay is what the site sells.
	Pay *payments.Service
	// keel:payments end
	Files *storage.Service // keel:uploads
}

func build(a *App) {
	sources := []string{
		"auth",
		"storage",  // keel:uploads
		"payments", // keel:payments
	}
	_ = sources
	// keel:payments begin
	a.Pay = payments.New(stripe.Name, 30*24*time.Hour)
	// keel:api begin
	api.Guard(a.Pay)
	// keel:api end
	// keel:payments end
	_ = context.Background()
}

// keel:uploads begin

// newFiles returns the storage service.
func newFiles() *storage.Service { return storage.New() }

// keel:uploads end
`

func TestMarkedCodeOfPiecesLeftOutIsDropped(t *testing.T) {
	strip := func(list string) string {
		t.Helper()
		with, err := parsePieces(list)
		if err != nil {
			t.Fatal(err)
		}
		out, err := stripPieces("site.go", []byte(markedGo), with)
		if err != nil {
			t.Fatalf("--with %q: %v", list, err)
		}
		if strings.Contains(string(out), "keel:") {
			t.Errorf("--with %q leaves a marker in:\n%s", list, out)
		}
		return string(out)
	}
	has := func(out string, want bool, texts ...string) {
		t.Helper()
		for _, text := range texts {
			if strings.Contains(out, text) != want {
				t.Errorf("want %q present=%v in:\n%s", text, want, out)
			}
		}
	}

	none := strip("")
	has(none, false, "payments", "stripe", "storage", "api", `"time"`, "newFiles", "Pay", "Files")
	has(none, true, `"context"`, `"example.com/pgx/v5"`, `"auth",`, "Pool *pgx.Pool", "_ = context.Background()")

	// A block inside a block is kept only with both pieces.
	pay := strip("payments")
	has(pay, true, `"example.com/keel/payments"`, `"example.com/keel/payments/stripe"`, `"time"`, "Pay *payments.Service", "// Pay is what the site sells.", `"payments",`)
	has(pay, false, "api.Guard", `"example.com/keel/api"`, "storage")
	has(strip("api"), false, "api.Guard", `"example.com/keel/api"`)
	has(strip("payments,api"), true, "api.Guard(a.Pay)", `"example.com/keel/api"`)

	up := strip("uploads")
	has(up, true, "Files *storage.Service\n", `"storage",`, "// newFiles returns the storage service.")
	has(up, false, "payments", `"time"`)

	// With every piece the code is as written, less the markers.
	all := strip("all")
	has(all, true, "api.Guard(a.Pay)", "newFiles", "Files *storage.Service\n", `"payments",`)
}

func TestAFileWithNoMarkersIsLeftAsItIs(t *testing.T) {
	// Not formatted, and with an import nothing uses: neither is touched.
	src := "package x\nimport \"os\"\n   var a = 1 // the keel: of the ship\n"
	out, err := stripPieces("x.go", []byte(src), nil)
	if err != nil || string(out) != src {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestBlocksInSettingsAndMarkdown(t *testing.T) {
	env := "PORT=8080\n\n# keel:payments begin\n# Stripe.\n# STRIPE_SECRET_KEY=\n# keel:payments end\n\n# The end.\n"
	out, err := stripPieces(".env.example", []byte(env), nil)
	if err != nil || string(out) != "PORT=8080\n\n# The end.\n" {
		t.Errorf("settings without the piece: %q, %v", out, err)
	}
	out, err = stripPieces(".env.example", []byte(env), allPieces())
	if err != nil || string(out) != "PORT=8080\n\n# Stripe.\n# STRIPE_SECRET_KEY=\n\n# The end.\n" {
		t.Errorf("settings with the piece: %q, %v", out, err)
	}
	md := "- The core.\n<!-- keel:admin begin -->\n- The admin panel.\n<!-- keel:admin end -->\n- The end.\n"
	out, err = stripPieces("README.md", []byte(md), nil)
	if err != nil || string(out) != "- The core.\n- The end.\n" {
		t.Errorf("markdown without the piece: %q, %v", out, err)
	}
	out, err = stripPieces("README.md", []byte(md), allPieces())
	if err != nil || string(out) != "- The core.\n- The admin panel.\n- The end.\n" {
		t.Errorf("markdown with the piece: %q, %v", out, err)
	}
}

func TestBadMarkersAreRefused(t *testing.T) {
	for name, src := range map[string]string{
		"an unknown piece":       "package x\n\nvar a = 1 // keel:billing\n",
		"an unknown block":       "package x\n\n// keel:billing begin\nvar a = 1\n// keel:billing end\n",
		"a block never closed":   "package x\n\n// keel:admin begin\nvar a = 1\n",
		"a block closed twice":   "package x\n\n// keel:admin begin\nvar a = 1\n// keel:admin end\n// keel:admin end\n",
		"blocks that cross":      "package x\n\n// keel:admin begin\n// keel:api begin\nvar a = 1\n// keel:admin end\n// keel:api end\n",
		"a marker with a typo":   "package x\n\n// keel:admin start\nvar a = 1\n",
		"code that cannot stand": "package x\n\nfunc f() int {\n\treturn 1 // keel:admin\n}\n\nfunc g() {\n",
	} {
		if _, err := stripPieces("x.go", []byte(src), nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// A settings file has no way to mark one line.
	if _, err := stripPieces(".env.example", []byte("# STRIPE_SECRET_KEY= # keel:payments\n"), nil); err == nil {
		t.Error("a line marker in a settings file was accepted")
	}
}

func TestImportNames(t *testing.T) {
	for path, want := range map[string]string{
		"net/http":                                "http",
		"github.com/go-chi/chi/v5":                "chi",
		"github.com/jackc/pgx/v5/pgxpool":         "pgxpool",
		"github.com/freddiehdxd/keel/mail/outbox": "outbox",
		"github.com/a-h/templ":                    "templ",
		"example.com/v":                           "v",
	} {
		if got := importName(path); got != want {
			t.Errorf("importName(%q) = %q, want %q", path, got, want)
		}
	}
}
