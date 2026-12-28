package sdk

import (
	"testing"

	"github.com/kario-os/kario/ui"
)

// A section with words is a heading to the screen reader, as KarioUI's
// is; one without is a rule between groups and is not.
func TestSectionIsAHeading(t *testing.T) {
	if n := Section("Seeing"); n.Kind != ui.KindSection || n.Text != "Seeing" || n.Role != ui.RoleHeading {
		t.Errorf("a section with words: %+v", n)
	}
	if n := Section(""); n.Kind != ui.KindSection || n.Role != "" {
		t.Errorf("a rule: %+v", n)
	}
}
