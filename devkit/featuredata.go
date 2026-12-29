package devkit

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// example is a separate Go module, so its files don't ship in Keel's
// module zip. Only the site runner needs this snapshot. The example is
// the source of truth, checked against the snapshot by the tests.
//
//go:embed featuredata/blank.txt
var blankFeatures []byte

// blankSnapshot packages just the files that vary with --with. Never
// include developer settings or unrelated files from a checkout.
func blankSnapshot(root string) ([]byte, error) {
	names := []string{"cmd/server/main.go", "internal/site/site.go", "internal/site/handlers.go", "internal/site/messages.go", "internal/site/site_test.go", "README.md", ".env.example"}
	for name := range pieceFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	for _, name := range names {
		dir := filepath.Join(root, "example", blankDir)
		if sharedWithBlank(name) {
			dir = filepath.Join(root, "example")
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		if strings.HasSuffix(name, "_templ.go") {
			data = bytes.ReplaceAll(data, []byte("FileName: `"+blankDir+"/"), []byte("FileName: `"))
		}
		fmt.Fprintf(&buf, "-- %s --\n", name)
		buf.Write(data)
		if !bytes.HasSuffix(data, []byte("\n")) {
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes(), nil
}

func updateBlankSnapshot(root string) error {
	data, err := blankSnapshot(root)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, "devkit", "featuredata", "blank.txt"), data, 0644)
}

// featureTemplates reads the named sections from the embedded snapshot.
func featureTemplates() map[string][]byte {
	files := map[string][]byte{}
	var name string
	for line := range bytes.Lines(blankFeatures) {
		if bytes.HasPrefix(line, []byte("-- ")) && bytes.HasSuffix(line, []byte(" --\n")) {
			name = string(line[3 : len(line)-4])
			continue
		}
		files[name] = append(files[name], line...)
	}
	return files
}
