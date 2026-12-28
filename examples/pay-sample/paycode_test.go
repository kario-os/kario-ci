package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// The payment rule (keystore.PayRefusal) on the key service's own
// attestations: under developer mode only a development build of one of
// devKeys pays, a phone locked again pays, and the home screen and the
// pay step say why not.
func TestPayRefusal(t *testing.T) {
	dir := t.TempDir()
	s, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	const app, ours, theirs = "com.example.pay", "b3VyIGRldmVsb3BlcidzIGtleQ==", "YW5vdGhlciBkZXZlbG9wZXI="
	saved := devKeys
	t.Cleanup(func() { devKeys = saved })
	devKeys = []string{ours}
	devMode := tr.T("✗ No payments in developer mode: turn it off in Settings to pay")
	n := 0
	check := func(name string, env ui.AttestSignals, want string) {
		t.Helper()
		n++
		nonce := fmt.Sprint(n)
		a, err := s.AttestWith(app, nonce, "", env)
		if err != nil {
			t.Fatal(err)
		}
		if got, refusal := judge(root, a, app, nonce); got != a || refusal != want {
			t.Errorf("%s: attestation %v, refusal %q, want %q", name, got != nil, refusal, want)
		}
	}
	check("developer mode off", ui.AttestSignals{}, "")
	check("developer mode", ui.AttestSignals{DeveloperMode: true}, devMode)
	check("USB debugging", ui.AttestSignals{DeveloperMode: true, USBDebugging: true}, devMode)
	check("our development build", ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: ours}, "")
	check("another developer's build", ui.AttestSignals{DeveloperMode: true, DevInstall: true, DevKey: theirs}, devMode)
	if err := s.SetUnlocked(true); err != nil {
		t.Fatal(err)
	}
	check("unlocked", ui.AttestSignals{}, tr.T("✗ Device not trusted: %s", tr.T("The device is unlocked; this app does not pay on unlocked devices")))
	if err := s.SetUnlocked(false); err != nil {
		t.Fatal(err)
	}
	check("locked again", ui.AttestSignals{}, "")
	check("locked again, developer mode", ui.AttestSignals{DeveloperMode: true}, devMode)

	a, err := s.AttestWith(app, "asked", "", ui.AttestSignals{})
	if err != nil {
		t.Fatal(err)
	}
	notTrusted := tr.T("✗ Device not trusted: %s", "")
	if got, refusal := judge(root, a, app, "another"); got != nil || !strings.HasPrefix(refusal, notTrusted) || refusal == notTrusted {
		t.Errorf("another nonce: attestation %v, refusal %q", got != nil, refusal)
	}

	shows := func(s ui.Screen, text string) bool {
		for _, n := range s.Body {
			if n.Text == text {
				return true
			}
		}
		return false
	}
	w := &wallet{att: a, refusal: devMode}
	for _, s := range []ui.Screen{w.homeScreen(), w.securityScreen(), refusedScreen(devMode)} {
		if !shows(s, devMode) {
			t.Errorf("%s does not say why it does not pay", s.ID)
		}
	}
	if w.refusal = ""; !shows(w.homeScreen(), tr.T("✓ Device trusted · hardware key attestation (simulated)")) {
		t.Error("the home screen does not say the device is trusted")
	}
}

// The payment code is a barcode a laser scanner reads and a QR code, both
// on a secure surface and asking for full brightness.
func TestPaycodeForTheTill(t *testing.T) {
	n := paycodeNumber("aEXEy1r0Wp/G")
	if len(n) != 18 || !strings.HasPrefix(n, "28") || strings.Trim(n, "0123456789") != "" {
		t.Fatalf("payment code number %q", n)
	}
	if paycodeNumber("aEXEy1r0Wp/G") != n || paycodeNumber("bEXEy1r0Wp/G") == n {
		t.Error("the number does not follow the signature")
	}
	w := &wallet{code: "PAYCODE|U8848|1|sig", number: n, codeAt: time.Now()}
	var bar, qr bool
	for _, node := range w.paycodeScreen().Body {
		if node.Kind != ui.KindImage {
			continue
		}
		if !node.Secure || !node.Bright {
			t.Errorf("%s: secure %v, bright %v", node.Src, node.Secure, node.Bright)
		}
		bar = bar || node.Src == "bar:"+n
		qr = qr || node.Src == "qr:"+w.code
	}
	if !bar || !qr {
		t.Errorf("barcode %v, QR code %v", bar, qr)
	}
}

// A transfer's amount in yuan takes a decimal point, which the system's
// on-screen keypad then has a key for (Accept).
func TestTransferAmountTakesAPoint(t *testing.T) {
	var amount ui.Node
	for _, n := range (&wallet{}).transferScreen().Body {
		if n.ID == "amount" {
			amount = n
		}
	}
	for _, s := range []string{"12.50", "100", "0.5"} {
		if _, err := parseYuan(s); err != nil || strings.Trim(s, "0123456789"+amount.Accept) != "" || amount.Keyboard != ui.KeyboardNumber {
			t.Errorf("%q: %v; the amount field %+v", s, err, amount)
		}
	}
}

// The bills, a bill and the bank card pages are whole secure pages; the
// others are not (the payment code hides only its images, secure nodes).
func TestSecurePages(t *testing.T) {
	paid := &bill{id: "P1", title: "Cafe", kind: "P", amount: 1800, at: time.Now(), proof: &ui.KeyProof{DeviceID: "PH-1"}}
	got := &bill{id: "R1", title: "From Zhang", kind: "R", amount: 8800, income: true, at: time.Now()}
	w := &wallet{balance: 100, bills: []*bill{paid, got}, cards: []string{"6222020200112233"}}
	for _, s := range []ui.Screen{w.billsScreen(), (&wallet{}).billsScreen(), billScreen(paid), billScreen(got), w.cardsScreen(), (&wallet{}).cardsScreen(), w.addCardScreen()} {
		if !s.Secure {
			t.Errorf("%s (%s) is not a secure page", s.ID, s.Title)
		}
	}
	for _, s := range []ui.Screen{w.homeScreen(), w.paycodeScreen(), w.transferScreen(), w.securityScreen()} {
		if s.Secure {
			t.Errorf("%s is a secure page", s.ID)
		}
	}
}

// The Security page says in every language that a new payment PIN voids
// the fingerprint key, as a change of the fingerprints does
// (keystore.SetPayPIN).
func TestSecurityPageBioKeyVoided(t *testing.T) {
	for lang, want := range map[string]string{
		"en":      "void once the fingerprints or the payment PIN change",
		"zh-Hans": "\u6307\u7eb9\u6216\u652f\u4ed8\u5bc6\u7801\u6709\u53d8\u52a8\u5373\u4f5c\u5e9f",
		"zh-Hant": "\u6307\u7d0b\u6216\u652f\u4ed8\u5bc6\u78bc\u6709\u8b8a\u52d5\u5373\u4f5c\u5ee2",
		"es":      "se anula si cambian las huellas o el PIN de pago",
	} {
		t.Setenv("PHONE_LANG", lang)
		line := ""
		for _, n := range (&wallet{}).securityScreen().Body {
			if strings.HasPrefix(n.Text, bioKey) {
				line = n.Text
			}
		}
		if !strings.Contains(line, want) {
			t.Errorf("%s: the Security page's %s line is %q, want it to hold %q", lang, bioKey, line, want)
		}
	}
}

func TestBankCard(t *testing.T) {
	for in, want := range map[string]string{
		"6222 0202 0011 2233":  "6222020200112233",
		"6222020200112233999":  "6222020200112233999",
		"622202020011223":      "",
		"62220202001122339999": "",
		"6222-0202-0011-2233":  "",
	} {
		if got := cardNumber(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if c := bankCode("6222020200112233"); len(c) != 6 || c != bankCode("6222020200112233") || c == bankCode("6222020200112234") {
		t.Errorf("bank code %q", c)
	}
	if bankCode("6222020200112233") != "233329" {
		t.Error("the selftest's bank SMS (shell/selftest.script) sends 233329 for its card")
	}
}
