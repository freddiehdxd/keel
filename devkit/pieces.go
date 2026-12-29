package devkit

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The blank starter is exported with the pieces a site asks for and nothing
// else. Accounts, mail, background jobs, the security middleware, alerts,
// metrics and backups are always there. Everything a piece adds to the
// site's own code is marked in the source, in one of two ways:
//
//	a.Pay = payments.New(...) // keel:payments
//
// marks one line, and
//
//	// keel:payments begin
//	...
//	// keel:payments end
//
// marks a block. An export keeps the marked code of the pieces it was asked
// for, drops the rest, and takes every marker out, so an exported site has
// plain code and no trace of the choice. In a .md file a block is marked
// with <!-- keel:payments begin -->, in a settings file with
// # keel:payments begin. Whole files that belong to a piece are listed in
// pieceFiles.
//
// The marked source is ordinary code that builds with every piece in it:
// that is how the example compiles and tests it. What an export may leave
// out is checked by building exports with each piece left out.

// starterPieces are the pieces an export of the blank starter can ask for.
var starterPieces = []string{"admin", "api", "cookies", "payments", "uploads"}

// pieceAbout says what each piece is, for the usage text.
var pieceAbout = map[string]string{
	"admin":    "the admin panel, with the settings an admin changes and maintenance mode",
	"api":      "the JSON API and personal access tokens",
	"cookies":  "the cookie consent banner",
	"payments": "plans, checkout and the billing page, through Stripe",
	"uploads":  "file uploads from the browser to storage",
}

// pieceFiles lists the files of the exported site that belong to one piece
// as a whole. They are left out with it.
var pieceFiles = map[string]string{
	"internal/site/cookies.templ":    "cookies",
	"internal/site/cookies_templ.go": "cookies",
	"internal/site/refunds.templ":    "payments",
	"internal/site/refunds_templ.go": "payments",
}

// parsePieces reads the value of --with: piece names separated by commas,
// "all" for every piece, "" for none.
func parsePieces(list string) (map[string]bool, error) {
	with := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
		case name == "all":
			for _, p := range starterPieces {
				with[p] = true
			}
		case slices.Contains(starterPieces, name):
			with[name] = true
		default:
			return nil, fmt.Errorf("there is no piece called %q. The pieces are: %s, or all", name, strings.Join(starterPieces, ", "))
		}
	}
	return with, nil
}

// allPieces is every piece, as parsePieces("all") returns it.
func allPieces() map[string]bool {
	with, _ := parsePieces("all")
	return with
}

// piecesText names the chosen pieces for a message.
func piecesText(with map[string]bool) string {
	var names []string
	for _, p := range starterPieces {
		if with[p] {
			names = append(names, p)
		}
	}
	if len(names) == 0 {
		return "no optional pieces"
	}
	return "the pieces " + strings.Join(names, ", ")
}

var (
	// blockMarker is a line that opens or closes a marked block, in the
	// comment syntax of Go, of a settings file or of Markdown.
	blockMarker = regexp.MustCompile(`^(?://|#|<!--)\s*keel:([a-z]+) (begin|end)\s*(?:-->)?$`)
	// lineMarker ends a marked line of Go.
	lineMarker = regexp.MustCompile(`\s*// keel:([a-z]+)$`)
	// looseMarker finds a comment that names a piece the way a marker does.
	// One that is neither of the two forms above is a mistake.
	looseMarker = regexp.MustCompile(`(?://|#|<!--)\s*keel:([a-z]+)\b`)
)

// stripPieces returns the file's content for an export with the given
// pieces: marked code of other pieces is dropped, and every marker is
// taken out. A file with no markers is returned as it is. In a Go file the
// imports that are no longer used go too, and the result is formatted.
// Only Go files can mark single lines.
func stripPieces(name string, data []byte, with map[string]bool) ([]byte, error) {
	if !bytes.Contains(data, []byte("keel:")) {
		return data, nil
	}
	isGo := strings.HasSuffix(name, ".go")
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var out []string
	var open []string // the blocks the current line is inside, outermost first
	hidden := 0       // how many of them are being left out
	changed := false
	for i, line := range lines {
		where := fmt.Sprintf("%s:%d", name, i+1)
		trimmed := strings.TrimSpace(line)
		if m := blockMarker.FindStringSubmatch(trimmed); m != nil {
			piece, edge := m[1], m[2]
			if !slices.Contains(starterPieces, piece) {
				return nil, fmt.Errorf("%s: there is no piece called %q", where, piece)
			}
			changed = true
			if edge == "begin" {
				open = append(open, piece)
				if !with[piece] {
					hidden++
				}
				continue
			}
			if len(open) == 0 || open[len(open)-1] != piece {
				return nil, fmt.Errorf("%s: this closes a block of %q that is not the innermost open one", where, piece)
			}
			open = open[:len(open)-1]
			if !with[piece] {
				hidden--
			}
			continue
		}
		if hidden > 0 {
			continue
		}
		if m := lineMarker.FindStringSubmatch(line); m != nil && isGo {
			piece := m[1]
			if !slices.Contains(starterPieces, piece) {
				return nil, fmt.Errorf("%s: there is no piece called %q", where, piece)
			}
			changed = true
			if !with[piece] {
				continue
			}
			line = strings.TrimSuffix(line, m[0])
		} else if m := looseMarker.FindStringSubmatch(line); m != nil && slices.Contains(starterPieces, m[1]) {
			return nil, fmt.Errorf("%s: this names the piece %q but is not written as a marker: end a line of Go with \"// keel:%s\", or put \"keel:%s begin\" and \"keel:%s end\" on comment lines of their own", where, m[1], m[1], m[1], m[1])
		}
		out = append(out, line)
	}
	if len(open) > 0 {
		return nil, fmt.Errorf("%s: the block of %q is never closed", name, open[len(open)-1])
	}
	if !changed {
		return data, nil
	}
	text := strings.Join(out, "\n")
	if !isGo {
		// Where a block went, the blank lines around it would add up.
		for strings.Contains(text, "\n\n\n") {
			text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
		}
		return []byte(text), nil
	}
	text, err := dropUnusedImports(name, text)
	if err != nil {
		return nil, err
	}
	formatted, err := format.Source([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%s does not parse once the pieces left out are gone: %w", name, err)
	}
	return formatted, nil
}

// dropUnusedImports removes the imports nothing in the file refers to any
// more. It goes by the name each import is used under: the one it was given,
// or the last part of its path (the part before a version such as "/v5").
// That is enough for a site's files, and whatever it gets wrong shows as a
// build failure in the tests that build the exports.
func dropUnusedImports(name, text string) (string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, text, parser.SkipObjectResolution)
	if err != nil {
		return "", fmt.Errorf("%s does not parse once the pieces left out are gone: %w", name, err)
	}
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok {
				used[id.Name] = true
			}
		}
		return true
	})
	drop := map[int]bool{} // line numbers, from 1
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return "", err
		}
		as := importName(importPath)
		if spec.Name != nil {
			as = spec.Name.Name
		}
		if as == "_" || as == "." || used[as] {
			continue
		}
		start, end := fset.Position(spec.Pos()).Line, fset.Position(spec.End()).Line
		if start != end {
			return "", errors.New(name + ": an import is written over more than one line")
		}
		drop[start] = true
	}
	if len(drop) == 0 {
		return text, nil
	}
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for i, line := range lines {
		if !drop[i+1] {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n"), nil
}

// importName is the name a package is used under when its import gives
// none: the last part of the path, or the one before it when the last part
// is a major version.
func importName(importPath string) string {
	base := path.Base(importPath)
	if len(base) > 1 && base[0] == 'v' && strings.Trim(base[1:], "0123456789") == "" {
		base = path.Base(path.Dir(importPath))
	}
	return base
}

// hasPieceMarker reports whether a file marks anything for a piece.
func hasPieceMarker(data []byte) bool {
	if !bytes.Contains(data, []byte("keel:")) {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if blockMarker.MatchString(line) || lineMarker.MatchString(line) {
			return true
		}
	}
	return false
}
