// Package i18ntest sets the process's language for a test.
package i18ntest

import (
	"testing"

	"github.com/kario-os/kario/i18n"
)

// SetLang makes tag the process's language (i18n.SetLang, the canonical
// tag returned) until t ends, then puts back the language before it: a
// test reading a translated message gets the language it set, whatever
// PHONE_LANG is and whichever tests ran before. The language is the whole
// process's, so a test calling it does not run in parallel. Once set, the
// language no longer follows PHONE_LANG: a package whose tests choose it
// with t.Setenv("PHONE_LANG", ...) calls this nowhere.
func SetLang(t testing.TB, tag string) string {
	t.Helper()
	was := i18n.Lang()
	t.Cleanup(func() { i18n.SetLang(was) })
	return i18n.SetLang(tag)
}
