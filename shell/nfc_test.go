package shell

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The system's apps and the samples hold to the card rules the Shell
// applies: one that breaks them has all its cards left out of Cards, with
// one line in the Shell's log.
func TestShippedManifestsNFCCards(t *testing.T) {
	var paths []string
	for _, dir := range []string{"apps", "examples"} {
		p, _ := filepath.Glob(filepath.Join("..", dir, "*", "manifest.json"))
		paths = append(paths, p...)
	}
	cards := 0
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m Manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		cards += len(m.NFC)
		if err := ui.CheckNFCCards(m.NFC, m.Permissions, offeredLang); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if cards == 0 {
		t.Fatalf("no nfc card in %d manifests", len(paths))
	}
}

// On a board without NFC phone-nfcd exits and leaves no socket: an app's
// NFC requests answer at once that the phone has none (Settings and Cards
// show it), not after the broker's dial retries with a socket error.
func TestNoNFCWithoutNfcd(t *testing.T) {
	c := snapCore(t)
	app := &App{M: &Manifest{ID: appCards, Name: "Cards", Permissions: []string{ui.PermSystem}}, running: true}
	for _, m := range []ui.Msg{req(ui.CapNFCState, nil), req(ui.CapNFCSet, ui.NFCSetArgs{Key: ui.NFCSetEnabled, On: true})} {
		var r answer
		t0 := time.Now()
		c.broker.dispatchNFC(app, m, r.reply)
		for r.n == 0 && time.Since(t0) < 5*time.Second {
			select {
			case f := <-c.Events():
				f()
			case <-time.After(10 * time.Millisecond):
			}
		}
		if d := time.Since(t0); r.err == nil || r.err.Error() != "this phone has no NFC" || d > time.Second {
			t.Errorf("%s: %v after %v", m.Cap, r.err, d)
		}
	}
}

// The script's readers that select no AID (nfc reader nfc-a, iso-dep)
// reach nfcd's sim.tap with their command, the answer they want and the
// UIDs they open for; a tap naming another card than nfcd tells fails,
// and so does a reader without the answer it wants.
func TestNFCNativeReaderStep(t *testing.T) {
	c := snapCore(t)
	var mu sync.Mutex
	var asked []string
	startFakeProc(t, c.nfcSock(), func(method string, params json.RawMessage) (any, error) {
		if method != svc.NFCSimTap {
			return map[string]bool{"ok": true}, nil
		}
		var a svc.NFCTapArgs
		_ = json.Unmarshal(params, &a)
		mu.Lock()
		asked = append(asked, fmt.Sprintf("%s %s %s %s %v", a.Kind, a.Name, a.Command, a.Answer, a.Accept))
		mu.Unlock()
		return svc.NFCTapRes{OK: true, Note: "read", Card: "com.example.setransit/campus", Name: "Chip campus card"}, nil
	})
	run := func(script string) *Runner {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run(script)
		return r
	}
	r := run("== readers\n" +
		"nfc reader gate nfc-a 3004 6985 04A1B2C3,04D5E6F7\n" +
		"nfc reader library iso-dep 9060000000 6985\n" +
		"nfc tap gate ok Chip campus card\n" +
		"nfc tap library ok Chip campus card\n")
	if got := caseLine(r.Cases); got != "readers PASS" {
		t.Fatalf("got %s: %s", got, r.Cases[0].Message)
	}
	mu.Lock()
	got := strings.Join(asked, "\n")
	mu.Unlock()
	if want := "nfc-a gate 3004 6985 [04A1B2C3 04D5E6F7]\niso-dep library 9060000000 6985 []"; got != want {
		t.Fatalf("nfcd was asked (kind, name, command, answer, accept):\n%s\nwant\n%s", got, want)
	}
	r = run("== another card\nnfc tap gate ok Office\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "another card FAIL" || !strings.Contains(m, `gate saw the card "Chip campus card", not "Office"`) {
		t.Fatalf("got %s: %s", got, m)
	}
	r = run("== no answer\nnfc reader short nfc-a 3004\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "no answer FAIL" || !strings.Contains(m, "nfc-a|iso-dep <command> <answer>") {
		t.Fatalf("got %s: %s", got, m)
	}
}

// The script's FeliCa reader (nfc reader felica) reaches nfcd's sim.tap
// with its system code, its command and the answer it wants; a refusal is
// a fail step's pass and an ok step's failure, and a reader without its
// answer fails with the usage message.
func TestNFCFeliCaReaderStep(t *testing.T) {
	c := snapCore(t)
	var mu sync.Mutex
	var asked []string
	startFakeProc(t, c.nfcSock(), func(method string, params json.RawMessage) (any, error) {
		if method != svc.NFCSimTap {
			return map[string]bool{"ok": true}, nil
		}
		var a svc.NFCTapArgs
		_ = json.Unmarshal(params, &a)
		mu.Lock()
		asked = append(asked, fmt.Sprintf("%s %s %s %s %s %v", a.Kind, a.Name, a.SystemCode, a.Command, a.Answer, a.Accept))
		mu.Unlock()
		if a.SystemCode != "4B41" {
			return svc.NFCTapRes{Note: "no card for system code " + a.SystemCode, Card: "d1", Name: "Office"}, nil
		}
		return svc.NFCTapRes{OK: true, Note: "read", Card: "com.example.setransit/campus", Name: "Chip campus card"}, nil
	})
	run := func(script string) *Runner {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run(script)
		return r
	}
	r := run("== felica\n" +
		"nfc reader campus felica 4B41 06010B00018000 6985\n" +
		"nfc reader rail felica 0003 06010F09018000 6985\n" +
		"nfc tap campus ok Chip campus card\n" +
		"nfc tap rail fail\n")
	if got := caseLine(r.Cases); got != "felica PASS" {
		t.Fatalf("got %s: %s", got, r.Cases[0].Message)
	}
	mu.Lock()
	got := strings.Join(asked, "\n")
	mu.Unlock()
	if want := "felica campus 4B41 06010B00018000 6985 []\nfelica rail 0003 06010F09018000 6985 []"; got != want {
		t.Fatalf("nfcd was asked (kind, name, system code, command, answer, accept):\n%s\nwant\n%s", got, want)
	}
	r = run("== refused\nnfc tap rail ok\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "refused FAIL" || !strings.Contains(m, "rail: ok false (no card for system code 0003)") {
		t.Fatalf("got %s: %s", got, m)
	}
	r = run("== no answer\nnfc reader short felica 4B41 06010B00018000\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "no answer FAIL" || !strings.Contains(m, "felica <system code> <command> <answer>") {
		t.Fatalf("got %s: %s", got, m)
	}
}

// The script's till (nfc reader script) reaches nfcd's sim.tap with the
// SELECT of its AID and then its commands, each with the answer it wants;
// the Shell's log has each command and the card's answer, and so does the
// message of a tap that failed. A want other than hex digits, . and *, an
// AID that is none and a script longer than nfcd runs fail at the reader.
func TestNFCScriptReaderStep(t *testing.T) {
	c := snapCore(t)
	logged := c.log.Writer().(*tailLog)
	var mu sync.Mutex
	var asked []string
	startFakeProc(t, c.nfcSock(), func(method string, params json.RawMessage) (any, error) {
		if method != svc.NFCSimTap {
			return map[string]bool{"ok": true}, nil
		}
		var a svc.NFCTapArgs
		_ = json.Unmarshal(params, &a)
		mu.Lock()
		asked = append(asked, fmt.Sprintf("%s %s %v", a.Kind, a.Name, a.Steps))
		mu.Unlock()
		if a.Steps[0].Want == "6A82" {
			return svc.NFCTapRes{Note: "step 1 answered 9000, not 6A82", Card: "com.example.pay/pay", Name: "Pay sample payments", Answers: []string{"9000"}}, nil
		}
		return svc.NFCTapRes{OK: true, Note: "2 commands answered as wanted", Card: "com.example.pay/pay", Name: "Pay sample payments",
			Answers: []string{"9000", "01020304050607089000"}}, nil
	})
	run := func(script string) *Runner {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run(script)
		return r
	}
	r := run("== till\n" +
		"nfc reader till script F04B5350415901=9000 8070000008000003200000000108=................9000\n" +
		"nfc reader wrong script F04B5350415901=6A82 805C000204\n" +
		"nfc tap till ok Pay sample payments\n" +
		"nfc tap wrong fail\n")
	if got := caseLine(r.Cases); got != "till PASS" {
		t.Fatalf("got %s: %s", got, r.Cases[0].Message)
	}
	mu.Lock()
	got := strings.Join(asked, "\n")
	mu.Unlock()
	if want := "script till [{00A4040007F04B535041590100 9000} {8070000008000003200000000108 ................9000}]\n" +
		"script wrong [{00A4040007F04B535041590100 6A82} {805C000204 }]"; got != want {
		t.Fatalf("nfcd was asked (kind, name, steps):\n%s\nwant\n%s", got, want)
	}
	if l := logged.String(); !strings.Contains(l, `nfc tap till: ok=true card="Pay sample payments" (2 commands answered as wanted); `+
		`00A4040007F04B535041590100: 9000; 8070000008000003200000000108: 01020304050607089000`) {
		t.Fatalf("the Shell's log: %s", l)
	}
	r = run("== wrong\nnfc tap wrong ok\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "wrong FAIL" ||
		!strings.Contains(m, `wrong: ok false (step 1 answered 9000, not 6A82) at the card "Pay sample payments"; 00A4040007F04B535041590100: 9000`) {
		t.Fatalf("got %s: %s", got, m)
	}
	for _, bad := range []string{"F04B5350415901=90?0", "F04B=9000", "F04B5350415901" + strings.Repeat(" 805C000204", svc.NFCTapMaxSteps)} {
		r = run("== bad\nnfc reader bad script " + bad + "\n")
		if got := caseLine(r.Cases); got != "bad FAIL" {
			t.Errorf("%s: %s", bad, got)
		}
	}
}

// A tap on a card the controller's routing table had no room for says so
// and sends the user to Cards, where moving the card up makes room; the
// reader is not to blame. Like the other refusals it leaves the screen off.
func TestNFCNoRoomToast(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	const msg, name = "No room in the NFC chip for “%s”: move it up in Cards", "Feiqian T-Union card"
	c := &Core{log: log.New(testLog(t), "", 0)}
	c.screen.off = true
	for _, lang := range []string{i18n.English, i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		i18n.SetLang(lang)
		c.nfcResult(svc.NFCEvent{Event: svc.NFCEventResult, Card: "com.phone.wallet/union", Name: name, Reason: "no room"})
		want := tr.T(msg, name)
		if c.toast == nil || c.toast.body != want {
			t.Errorf("%s: toast %+v, want %q", lang, c.toast, want)
		}
		if lang != i18n.English && want == fmt.Sprintf(msg, name) {
			t.Errorf("%s: %q is not translated", lang, want)
		}
		if !c.screen.off {
			t.Fatalf("%s: the screen lit up", lang)
		}
	}
}
