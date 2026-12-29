package api

import (
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/ui"
)

// Every error sentence this package writes exists in Spanish, and the
// Spanish one takes the same values in the same order. A message added in
// English and not yet translated fails here by its key, so the gap is seen
// before a reader of Spanish meets an English sentence.
func TestSpanishMessagesMatchTheEnglishOnes(t *testing.T) {
	for _, problem := range i18n.CheckCatalog("es", "api.error.") {
		t.Error(problem)
	}
	n := 0
	for _, key := range ui.MessageKeys("es") {
		if strings.HasPrefix(key, "api.error.") {
			n++
		}
	}
	if n < 20 {
		t.Errorf("only %d Spanish messages start with %q; the check did not see the catalog", n, "api.error.")
	}
}
