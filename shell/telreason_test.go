package shell

import (
	"errors"
	"regexp"
	"strconv"
	"testing"
	"unicode"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// latinWord is a word in Latin letters; Chinese text writes these as they
// are.
var (
	latinWord   = regexp.MustCompile(`[A-Za-z]+`)
	latinInHans = map[string]bool{"SIM": true, "PIN": true, "PUK": true, "VoLTE": true}
)

// notChinese says what makes s no Chinese sentence for the user: no Han
// character, or an English word inside it.
func notChinese(s string) string {
	if !regexp.MustCompile(`\p{Han}`).MatchString(s) {
		return "no Chinese"
	}
	for _, w := range latinWord.FindAllString(s, -1) {
		if !latinInHans[w] {
			return "the English word " + w
		}
	}
	return ""
}

// The words of telephonyd's (and phone-smsd's, for a message) refusals,
// those the Shell knows and some it does not.
var telRefusals = []string{
	svc.TelErrNoNetwork, svc.TelErrRadioOff, svc.TelErrNoSIM, svc.TelErrSIMLocked, svc.TelErrEmergencyOnly,
	"invalid number '12a'", "ModemManager is not running", "ModemManager has no modem yet",
	"the modem cannot place calls (no Voice interface in ModemManager)", "no modem that can send SMS",
	"another call is being set up", "a call is ringing", "an emergency call is in progress", "two calls already",
	"no telephony service", "telephonyd: timeout",
}

// Every reason a call or a message does not go through has its text in
// English and in Chinese, no English inside the Chinese, and each its own
// (a specific reason, not one text for all).
func TestEveryTelReasonIsSaid(t *testing.T) {
	en, zh := tr.In(i18n.English), tr.In(i18n.SimplifiedChinese)
	for _, sms := range []bool{false, true} {
		seen := map[string]string{}
		for _, why := range ui.TelWhys {
			e, z := telWhyText(en, why, sms), telWhyText(zh, why, sms)
			if e == "" || e == why || unicode.IsLower([]rune(e)[0]) {
				t.Errorf("%s (sms %v) says %q in English", why, sms, e)
			}
			if bad := notChinese(z); bad != "" {
				t.Errorf("%s (sms %v) says %q in Chinese: %s", why, sms, z, bad)
			}
			if other, ok := seen[e]; ok {
				t.Errorf("%s and %s (sms %v) both say %q", why, other, sms, e)
			}
			seen[e] = why
		}
	}
	for words, want := range map[string]string{
		svc.TelErrNoNetwork: ui.TelWhyNoNetwork, svc.TelErrRadioOff: ui.TelWhyAirplane, svc.TelErrNoSIM: ui.TelWhyNoSIM,
		svc.TelErrSIMLocked: ui.TelWhySIMLocked, svc.TelErrEmergencyOnly: ui.TelWhyEmergencyOnly,
		"invalid number '+86 12a'": ui.TelWhyBadNumber, "the modem cannot place calls": ui.TelWhyModem,
	} {
		if got := telWhy(errors.New(words)); got != want {
			t.Errorf("telephonyd's %q stands for %q, want %q", words, got, want)
		}
	}

	seen := map[string]string{}
	for _, why := range append([]string{"", ui.TelWhyService}, ui.TelWhys...) {
		failed := ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: "failed", Cause: why,
			Error: "no network within reach"}
		e, z := callEnded(en, failed), callEnded(zh, failed)
		if bad := notChinese(z); bad != "" {
			t.Errorf("a call failed with cause %q says %q in Chinese: %s", why, z, bad)
		}
		if other, ok := seen[e]; ok {
			t.Errorf("causes %q and %q both say %q", why, other, e)
		}
		seen[e] = why
	}
	for _, reason := range []string{"hangup", "remote", "busy", "dropped", "failed"} {
		c := ui.TelCall{ID: "c1", Number: "10086", Dir: "out", State: "ended", Reason: reason, Connected: 100, Ended: 112}
		if bad := notChinese(callEnded(zh, c)); bad != "" {
			t.Errorf("a call ended %s says %q in Chinese: %s", reason, callEnded(zh, c), bad)
		}
	}
}

// telephonyd's refusals of a dial reach the app in the user's language,
// never in telephonyd's words.
func TestDialRefusalsInTheUsersWords(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	r := newCallRig(t)
	r.mu.Lock()
	r.refuse = map[string]string{}
	for i, words := range telRefusals {
		r.refuse["13800000"+strconv.Itoa(10+i)] = words
	}
	r.mu.Unlock()
	for i, words := range telRefusals {
		got := make(chan error, 1)
		r.loop(func() {
			r.c.broker.dispatchPhone(r.dialer, req(ui.CapTelDial, ui.DialArgs{Number: "13800000" + strconv.Itoa(10+i)}),
				func(_ any, err error) { got <- err })
		})
		err := <-got
		if err == nil {
			t.Errorf("%q: the dial went through", words)
			continue
		}
		if bad := notChinese(err.Error()); bad != "" {
			t.Errorf("telephonyd's %q reached the dialer as %q: %s", words, err, bad)
		}
	}
}

// So do its refusals of a message, which phone-smsd passes on.
func TestMessageRefusalsInTheUsersWords(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	i18n.SetLang(i18n.SimplifiedChinese)
	r := newCallRig(t)
	for _, words := range telRefusals {
		r.loop(func() {
			err := r.c.telRefusal(errors.New(words), true)
			if bad := notChinese(err.Error()); bad != "" {
				t.Errorf("telephonyd's %q refusing a message reached Messages as %q: %s", words, err, bad)
			}
		})
	}
}
