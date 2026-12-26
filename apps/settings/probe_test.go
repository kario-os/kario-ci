package main

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The verdict comes right under the process's uid and restrictions, above
// the checks: with 17 checks the screen no longer shows them all, and the
// selftest, which sees only the screen, waited for a verdict drawn below
// them. A failed check puts its ✗ in the verdict too.
func TestProbeVerdictAboveTheChecks(t *testing.T) {
	i18ntest.SetLang(t, "en")
	s := probe(&sdk.App{DataDir: t.TempDir()})
	if len(s.Body) < 4 {
		t.Fatalf("probe screen: %+v", s.Body)
	}
	verdict := s.Body[2]
	if verdict.Kind != ui.KindText || !strings.Contains(verdict.Text, "as expected") {
		t.Fatalf("third line %+v, want the verdict", verdict)
	}
	failed := false
	for i, n := range s.Body[3:] {
		if n.Kind != ui.KindItem {
			t.Errorf("line %d after the verdict is not a check: %+v", i+4, n)
		}
		failed = failed || strings.HasPrefix(n.Title, "✗")
	}
	if strings.HasPrefix(verdict.Text, "✗") != failed || (verdict.Style == ui.StyleWarn) != failed {
		t.Errorf("verdict %q (style %q) with a failed check %v", verdict.Text, verdict.Style, failed)
	}
}
