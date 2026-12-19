package i18ntest

import (
	"testing"

	"github.com/kario-os/kario/i18n"
)

// The language a test sets is the process's until the test ends, then the
// one before it again, however often the test set it.
func TestSetLang(t *testing.T) {
	SetLang(t, "es-MX")
	t.Run("a test", func(t *testing.T) {
		if got := SetLang(t, "zh-TW"); got != i18n.TraditionalChinese || i18n.Lang() != got {
			t.Fatalf("set %q, the process's %q", got, i18n.Lang())
		}
		SetLang(t, i18n.English)
		if i18n.Lang() != i18n.English {
			t.Fatalf("set again: %q", i18n.Lang())
		}
	})
	if i18n.Lang() != i18n.Spanish {
		t.Errorf("after the test: %q", i18n.Lang())
	}
}
