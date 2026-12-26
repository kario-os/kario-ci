package main

import (
	"testing"

	"github.com/kario-os/kario/i18n"
)

// The refusal checks' names, which reach tr.T through a variable that
// scripts/i18n-check.py does not see, are in every catalog.
func TestMessagesThroughVariablesTranslated(t *testing.T) {
	var msgs []string
	for _, c := range refusals {
		msgs = append(msgs, c.name)
	}
	if lack := i18n.Lacking(localeFS, msgs...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}
