package main

import (
	"regexp"
	"testing"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// notChinese says what makes s no Chinese sentence for the user: no Han
// character, or an English word inside it (Chinese writes SIM and VoLTE
// as they are).
func notChinese(s string) string {
	if !regexp.MustCompile(`\p{Han}`).MatchString(s) {
		return "no Chinese"
	}
	for _, w := range regexp.MustCompile(`[A-Za-z]+`).FindAllString(s, -1) {
		if w != "SIM" && w != "VoLTE" {
			return "the English word " + w
		}
	}
	return ""
}

// A failed call says why in the user's language, never in the modem's
// words: an emergency call with no network (the simulated modem's "no
// network within reach") and ModemManager's errors alike.
func TestFailedCallNeverInTheModemsWords(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	for _, words := range []string{"no network within reach", "the modem did not place the call: no service",
		"the network or the modem ended the call with an error"} {
		d, f := newTest()
		d.dial("112")
		f.answer(t, ui.CapTelDial, map[string]string{"call_id": "c1"}, nil)
		d.callEvent(ui.TelCall{ID: "c1", Number: "112", Dir: "out", State: "ended", Reason: "failed", Error: words, Emergency: true})
		if len(f.toasts) == 0 {
			t.Fatalf("%q: no word of the failure", words)
		}
		if bad := notChinese(f.toasts[len(f.toasts)-1]); bad != "" {
			t.Errorf("%q says %q: %s", words, f.toasts[len(f.toasts)-1], bad)
		}
	}
}

// The messages that reach tr.T through a variable, which
// scripts/i18n-check.py does not see, are in every catalog.
func TestMessagesThroughVariablesTranslated(t *testing.T) {
	var msgs []string
	for _, labels := range []map[string]string{stateLabel, resultLabel} {
		for _, m := range labels {
			msgs = append(msgs, m)
		}
	}
	if lack := i18n.Lacking(localeFS, msgs...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}

// Every cause of a failed call and every way a call ends has its own text
// in English and in Chinese, no English inside the Chinese.
func TestEveryCallEndIsSaid(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	say := func(lang string, c ui.TelCall) string {
		i18n.SetLang(lang)
		d, _ := newTest()
		return d.endMessage(c)
	}
	seen := map[string]string{}
	for _, why := range append([]string{"", ui.TelWhyService}, ui.TelWhys...) {
		c := ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "failed", Cause: why, Error: "no network within reach"}
		en, zh := say(i18n.English, c), say(i18n.SimplifiedChinese, c)
		if bad := notChinese(zh); bad != "" {
			t.Errorf("cause %q says %q in Chinese: %s", why, zh, bad)
		}
		if other, ok := seen[en]; ok {
			t.Errorf("causes %q and %q both say %q", why, other, en)
		}
		seen[en] = why
	}
	c := ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "failed", IMS: ui.IMSNotRegistered}
	if bad := notChinese(say(i18n.SimplifiedChinese, c)); bad != "" {
		t.Errorf("a call without VoLTE says %q: %s", say(i18n.SimplifiedChinese, c), bad)
	}
	for _, reason := range []string{"hangup", "remote", "busy", "dropped", "rejected", "missed"} {
		c := ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: reason, Connected: 100, Ended: 112}
		en, zh := say(i18n.English, c), say(i18n.SimplifiedChinese, c)
		if bad := notChinese(zh); bad != "" || en == zh {
			t.Errorf("a call ended %s says %q, in English %q: %s", reason, zh, en, bad)
		}
	}
}
