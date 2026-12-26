package shell

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

const transitSEAID = "F04B4152494F5345"

// fakeSE is phone-nfcd's secure element as the Shell sees it: it keeps
// what it was asked and lets one identity through its rules (allowed);
// those in events have the applets' transactions. hold, when set, keeps
// se.open waiting until it is closed; policies are the policies it took.
type fakeSE struct {
	mu       sync.Mutex
	allowed  string
	events   []string
	asked    []string
	args     []svc.NFCSEArgs
	ident    map[string]string
	hold     chan struct{}
	policies []svc.NFCPolicyArgs
}

func (f *fakeSE) handle(method string, params json.RawMessage) (any, error) {
	if method == svc.NFCPolicy {
		var p svc.NFCPolicyArgs
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.policies = append(f.policies, p)
		f.mu.Unlock()
	}
	if !strings.HasPrefix(method, "se.") {
		return map[string]bool{"ok": true}, nil
	}
	var a svc.NFCSEArgs
	_ = json.Unmarshal(params, &a)
	f.mu.Lock()
	f.asked, f.args = append(f.asked, method), append(f.args, a)
	hold := f.hold
	f.mu.Unlock()
	switch method {
	case svc.NFCSEReaders:
		return []ui.SEReader{{Name: "eSE1", Present: true}}, nil
	case svc.NFCSEOpen:
		if hold != nil {
			<-hold
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		s := fmt.Sprintf("e%d", len(f.asked))
		f.ident[s] = a.Identity
		return ui.SESession{Session: s}, nil
	case svc.NFCSEChannel:
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.ident[a.Session] != f.allowed {
			return nil, errors.New(ui.ErrSEDenied)
		}
		return ui.SEChannel{Channel: "c1", Select: "9000"}, nil
	case svc.NFCSEEvents:
		f.mu.Lock()
		defer f.mu.Unlock()
		if !slices.Contains(f.events, a.Identity) {
			return nil, errors.New(ui.ErrSEDenied)
		}
	}
	return map[string]bool{"ok": true}, nil
}

// last is the last request of method, and how many there were.
func (f *fakeSE) last(method string) (svc.NFCSEArgs, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out svc.NFCSEArgs
	n := 0
	for i, m := range f.asked {
		if m == method {
			out, n = f.args[i], n+1
		}
	}
	return out, n
}

func seRig(t *testing.T) (*Core, *fakeSE) {
	c := loopCore(t, t.TempDir())
	f := &fakeSE{ident: map[string]string{}}
	startFakeProc(t, c.nfcSock(), f.handle)
	return c, f
}

func seApp(id string, aids ...string) *App {
	return &App{M: &Manifest{ID: id, Name: id, Permissions: []string{ui.PermSE}, SEAIDs: aids}, running: true, ready: true,
		out: make(chan outbound, appOutQueue)}
}

// installed makes a an installed app whose developer's key is pub.
func installed(t *testing.T, a *App, pub ed25519.PublicKey) {
	a.M.installed, a.M.dir = true, t.TempDir()
	raw, _ := json.Marshal(installRecord{Developer: "Carol", DevPub: base64.StdEncoding.EncodeToString(pub)})
	if err := os.WriteFile(filepath.Join(a.M.dir, installRecordFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// imageKey records pub as the developer key of a, an app of the system
// image, as its build does: the developer's certificate beside its
// manifest.
func imageKey(t *testing.T, a *App, pub ed25519.PublicKey) {
	t.Helper()
	raw, _ := json.Marshal(pkg.DevCert{Name: "Carol", Pub: base64.StdEncoding.EncodeToString(pub), Store: "store"})
	if err := os.WriteFile(filepath.Join(a.M.dir, imageDevCert), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// seAsk is the app's request, answered.
func seAsk(t *testing.T, c *Core, a *App, m ui.Msg) answer {
	t.Helper()
	var r answer
	_ = c.onLoop(func() error { c.broker.dispatchSE(a, m, r.reply); return nil })
	until(t, c, "the answer to "+m.Cap, func() bool { return r.n > 0 })
	var out answer
	_ = c.onLoop(func() error { out = r; return nil })
	return out
}

// The manifest decides which AIDs an app may ask for, the element's rules
// which apps reach them: they name an installed app by its developer's
// key, an app of the system image by its ID.
func TestSEManifestAndRules(t *testing.T) {
	c, f := seRig(t)
	pub, _, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	f.allowed = key
	store := seApp("com.example.transit", transitSEAID)
	installed(t, store, pub)
	image := seApp("com.phone.transit", transitSEAID)
	_ = c.onLoop(func() error { c.apps = append(c.apps, store, image); return nil })

	if r := seAsk(t, c, store, req(ui.CapSEReaders, nil)); r.err != nil || len(r.data.([]ui.SEReader)) != 1 {
		t.Fatalf("readers: %+v %v", r.data, r.err)
	}
	r := seAsk(t, c, store, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}))
	if a, _ := f.last(svc.NFCSEOpen); r.err != nil || a.App != store.M.ID || a.Identity != key || a.Reader != "eSE1" {
		t.Fatalf("an installed app's session: %v, nfcd asked %+v, want its developer key's hash %s", r.err, a, key)
	}
	session := r.data.(ui.SESession).Session
	if r := seAsk(t, c, store, req(ui.CapSEChannel, ui.SEChannelArgs{Session: session, AID: "f04b4152494f5345"})); r.err != nil || r.data.(ui.SEChannel).Select != "9000" {
		t.Fatalf("a declared AID the rules allow: %+v %v", r.data, r.err)
	}
	_, before := f.last(svc.NFCSEChannel)
	if r := seAsk(t, c, store, req(ui.CapSEChannel, ui.SEChannelArgs{Session: session, AID: "F0465154524E53"})); r.err == nil || r.err.Error() != ui.ErrSEUndeclared {
		t.Fatalf("an AID the manifest does not declare: %v", r.err)
	}
	if _, n := f.last(svc.NFCSEChannel); n != before {
		t.Fatal("nfcd was asked for an AID the manifest does not declare")
	}

	r = seAsk(t, c, image, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}))
	if a, _ := f.last(svc.NFCSEOpen); r.err != nil || a.Identity != ui.SEImageApp+image.M.ID {
		t.Fatalf("a system app's session: %v, identity %q", r.err, a.Identity)
	}
	if r := seAsk(t, c, image, req(ui.CapSEChannel, ui.SEChannelArgs{Session: r.data.(ui.SESession).Session, AID: transitSEAID})); r.err == nil || r.err.Error() != ui.ErrSEDenied {
		t.Fatalf("an app the element's rules do not name: %v", r.err)
	}

	// No developer key known, a mini-program, no permission: nfcd is not
	// asked.
	_, opened := f.last(svc.NFCSEOpen)
	lost := seApp("com.example.lost", transitSEAID)
	lost.M.installed, lost.M.dir = true, t.TempDir()
	if r := seAsk(t, c, lost, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); r.err == nil || r.err.Error() != ui.ErrSEDenied {
		t.Fatalf("an installed app with no install record: %v", r.err)
	}
	mini := req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})
	mini.Origin = "m.example.com"
	if r := seAsk(t, c, store, mini); r.err == nil || !strings.Contains(r.err.Error(), "mini-program") {
		t.Fatalf("a mini-program: %v", r.err)
	}
	bare := seApp("com.example.bare", transitSEAID)
	bare.M.Permissions = nil
	_ = c.onLoop(func() error { c.broker.handle(bare, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); return nil })
	select {
	case o := <-bare.out:
		if !strings.Contains(o.m.Err, "permission not declared in manifest: "+ui.PermSE) {
			t.Fatalf("without the permission: %+v", o.m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer without the permission")
	}
	if _, n := f.last(svc.NFCSEOpen); n != opened {
		t.Fatalf("nfcd opened %d sessions it should not have", n-opened)
	}
}

// An app of the system image whose build recorded its developer's
// certificate is named by its key's hash, as the same app installed from
// a store is; one without, by image: and its ID. A record that holds no
// Ed25519 key names it by nothing. The developer's app (kario run) and an
// installed app go by their own, whatever certificate lies beside them.
func TestSEIdentityOfImageApps(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	c := &Core{}
	store := seApp("com.example.wallet", transitSEAID)
	installed(t, store, pub)
	sum := sha256.Sum256(pub)
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	if got := c.seIdentity(store); got != key {
		t.Fatalf("the installed app: %q, want %s", got, key)
	}

	image := seApp("com.example.wallet", transitSEAID)
	image.M.dir = t.TempDir()
	if got := c.seIdentity(image); got != ui.SEImageApp+image.M.ID {
		t.Fatalf("an app of the image without a developer key: %q", got)
	}
	imageKey(t, image, pub)
	if got := c.seIdentity(image); got != key {
		t.Fatalf("an app of the image with its developer key recorded: %q, want %s as the same app installed", got, key)
	}

	b64 := base64.StdEncoding.EncodeToString
	for _, bad := range []string{"", "{", `{"name":"Carol"}`, `{"pub":"not base64"}`, `{"pub":"` + b64(pub[:16]) + `"}`} {
		if err := os.WriteFile(filepath.Join(image.M.dir, imageDevCert), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := c.seIdentity(image); got != "" {
			t.Errorf("a record %q: %q, want no identity", bad, got)
		}
	}

	imageKey(t, image, pub)
	dev := &Core{cfg: Config{DevApp: image.M.dir}}
	if got := dev.seIdentity(image); got != ui.SEImageApp+image.M.ID {
		t.Fatalf("the developer's app with a certificate in its directory: %q", got)
	}
	other, _, _ := ed25519.GenerateKey(nil)
	imageKey(t, store, other)
	if got := c.seIdentity(store); got != key {
		t.Fatalf("an installed app with another key's certificate beside it: %q, want its install record's %s", got, key)
	}
}

// Card issuers write their rules for the identity they were given, once
// and outside the phone, so seIdentity's formula (the SHA-256 of the
// key's 32 raw bytes, not of its base64 text, in upper-case hex) is held
// to answers worked out without Go:
//
//	printf %s <key in hex> | xxd -r -p | sha256sum | tr a-f A-F
//	printf %s <key in base64> | base64 -d | sha256sum | tr a-f A-F
//
// for RFC 8032 §7.1 TEST 1's public key and for Feiqian's production key
// (the pub of feiqian's app/prod.cert, its dev.cert in the products'
// images), whose identity the issuers of its applets were given.
func TestSEIdentityKnownAnswers(t *testing.T) {
	rfc8032, _ := hex.DecodeString("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
	feiqian, _ := base64.StdEncoding.DecodeString("x2eMTZGwFYBxId69bdiyr1KOnFO9+ejivLxDFdeYmW8=")
	c := &Core{}
	for _, k := range []struct {
		name string
		pub  ed25519.PublicKey
		want string
	}{
		{"RFC 8032's test key", rfc8032, "21FE31DFA154A261626BF854046FD2271B7BED4B6ABE45AA58877EF47F9721B9"},
		{"Feiqian's production key", feiqian, "06A7F41380D6EFE4ADA4C513888C9FD7683B9A5554738441C75B03E3EAAADB9B"},
	} {
		image := seApp("com.phone.wallet", transitSEAID)
		image.M.dir = t.TempDir()
		imageKey(t, image, k.pub)
		if got := c.seIdentity(image); got != k.want {
			t.Errorf("%s in an image app's %s: %q, the issuers' rules name %s", k.name, imageDevCert, got, k.want)
		}
		store := seApp("com.example.wallet", transitSEAID)
		installed(t, store, k.pub)
		if got := c.seIdentity(store); got != k.want {
			t.Errorf("%s in an install record: %q, the issuers' rules name %s", k.name, got, k.want)
		}
	}
}

// A rule the issuer writes into the element's ARA-M through sim.se (as
// nfcd writes it) for the hash of an image app's recorded developer key
// lets that app's own se.open and se.channel reach the applet; an app of
// the image without one is not named by it, and sim.se takes no image:
// identity.
func TestImageAppReachedByTheRuleForItsKey(t *testing.T) {
	c := loopCore(t, t.TempDir())
	startSimElement(t, c)
	isd := strings.ToUpper(hex.EncodeToString(se.ISDAID))
	pub, _, _ := ed25519.GenerateKey(nil)
	wallet, plain := seApp("com.phone.wallet", isd), seApp("com.phone.transit", isd)
	wallet.M.dir, plain.M.dir = t.TempDir(), t.TempDir()
	imageKey(t, wallet, pub)
	var walletID, plainID string
	_ = c.onLoop(func() error {
		c.apps = append(c.apps, wallet, plain)
		walletID, plainID = c.SEIdentity(wallet.M.ID), c.SEIdentity(plain.M.ID)
		return nil
	})
	if err := c.nfcRPC(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Allow: []string{walletID}}, nil); err != nil {
		t.Fatalf("the issuer's rule for the wallet (%q): %v", walletID, err)
	}
	channel := func(a *App) (string, error) {
		r := seAsk(t, c, a, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: ui.SEReaderESE}))
		if r.err != nil {
			return "", r.err
		}
		r = seAsk(t, c, a, req(ui.CapSEChannel, ui.SEChannelArgs{Session: r.data.(ui.SESession).Session, AID: isd}))
		if r.err != nil {
			return "", r.err
		}
		return r.data.(ui.SEChannel).Select, nil
	}
	if sel, err := channel(wallet); err != nil || !strings.HasSuffix(sel, "9000") {
		t.Fatalf("the image app the rule names: %q %v", sel, err)
	}
	if _, err := channel(plain); err == nil || err.Error() != ui.ErrSEDenied {
		t.Fatalf("an image app without a developer key: %v, want %q", err, ui.ErrSEDenied)
	}
	if err := c.nfcRPC(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Allow: []string{plainID}}, nil); err == nil {
		t.Fatalf("sim.se took a rule for %q", plainID)
	}
}

// simSE is phone-nfcd's sim.se hook: a purse by element and AID, and what
// it was asked.
type simSE struct {
	mu     sync.Mutex
	asked  []svc.NFCSimSEArgs
	purses map[string]int
}

func (f *simSE) handle(method string, params json.RawMessage) (any, error) {
	if method != svc.NFCSimSE {
		return map[string]bool{"ok": true}, nil
	}
	var a svc.NFCSimSEArgs
	_ = json.Unmarshal(params, &a)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, a)
	k := cmp.Or(a.Reader, ui.SEReaderESE) + " " + a.AID
	switch {
	case a.Remove:
		delete(f.purses, k)
	case !a.Read:
		f.purses[k] = a.Balance
	}
	if b, ok := f.purses[k]; ok {
		return svc.NFCSimSERes{Balance: b}, nil
	}
	return svc.NFCSimSERes{Balance: -1}, nil
}

// The script's nfc se and se-balance reach the element they name, SIM1
// (the SIM over SWP) beside eSE1, and eSE1 when they name none.
func TestNFCSEStepsNameTheElement(t *testing.T) {
	const simAID = "F04B4152494F53494D"
	rig := func() (*Core, *simSE) {
		c := snapCore(t)
		f := &simSE{purses: map[string]int{}}
		startFakeProc(t, c.nfcSock(), f.handle)
		return c, f
	}
	c, f := rig()
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	r.Run("== se\n" +
		"nfc se " + transitSEAID + " 500 test.still\n" +
		"nfc se SIM1 " + simAID + " 900 test.still\n" +
		"nfc se-balance " + transitSEAID + " 500\n" +
		"nfc se-balance SIM1 " + simAID + " 900\n" +
		"nfc se-balance eSE1 " + transitSEAID + " 500\n" +
		"nfc se SIM1 " + simAID + " none\n" +
		"nfc se " + transitSEAID + " none\n")
	if got := caseLine(r.Cases); got != "se PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	f.mu.Lock()
	var got []string
	for _, a := range f.asked {
		got = append(got, fmt.Sprintf("%s %s %d %v %v %v", a.Reader, a.AID, a.Balance, a.Allow, a.Read, a.Remove))
	}
	left := len(f.purses)
	f.mu.Unlock()
	want := []string{
		" " + transitSEAID + " 500 [image:test.still] false false",
		"SIM1 " + simAID + " 900 [image:test.still] false false",
		" " + transitSEAID + " 0 [] true false",
		"SIM1 " + simAID + " 0 [] true false",
		"eSE1 " + transitSEAID + " 0 [] true false",
		"SIM1 " + simAID + " 0 [] false true",
		" " + transitSEAID + " 0 [] false true",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || left != 0 {
		t.Fatalf("nfcd was asked (reader, AID, balance, allow, read, remove):\n%s\nwant\n%s\n(%d purses left)", strings.Join(got, "\n"), strings.Join(want, "\n"), left)
	}

	c, f = rig()
	f.mu.Lock()
	f.purses["eSE1 "+transitSEAID] = 500
	f.mu.Unlock()
	out.Reset()
	r = &Runner{C: c, Out: &out}
	r.Run("== wrong element\nnfc se-balance SIM1 " + transitSEAID + " 500 300\n")
	if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "wrong element FAIL" || !strings.Contains(m, "SIM1's purse "+transitSEAID+" holds -1, not 500") {
		t.Fatalf("the eSE's purse read as the SIM's: %s: %s\n%s", got, m, out.String())
	}
}

// An app's sessions end when it ends; one nfcd opened just after the app
// ended is closed at once.
func TestSESessionsEndWithTheApp(t *testing.T) {
	c, f := seRig(t)
	a, idle := seApp("com.example.transit", transitSEAID), seApp("com.example.idle")
	_ = c.onLoop(func() error { c.apps = append(c.apps, a, idle); return nil })
	if r := seAsk(t, c, a, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"})); r.err != nil {
		t.Fatal(r.err)
	}
	_ = c.onLoop(func() error {
		idle.killed = true
		c.appExited(idle, nil)
		a.killed = true
		c.appExited(a, nil)
		return nil
	})
	until(t, c, "se.end", func() bool { _, n := f.last(svc.NFCSEEnd); return n > 0 })
	time.Sleep(100 * time.Millisecond)
	if end, n := f.last(svc.NFCSEEnd); n != 1 || end.App != a.M.ID {
		t.Fatalf("se.end %d times, last for %q: want once, for the app with a session", n, end.App)
	}

	f.mu.Lock()
	f.hold = make(chan struct{})
	f.mu.Unlock()
	_ = c.onLoop(func() error { a.running, a.killed = true, false; return nil })
	var r answer
	_ = c.onLoop(func() error {
		c.broker.dispatchSE(a, req(ui.CapSEOpen, ui.SEOpenArgs{Reader: "eSE1"}), r.reply)
		return nil
	})
	until(t, c, "se.open asked", func() bool { _, n := f.last(svc.NFCSEOpen); return n == 2 })
	_ = c.onLoop(func() error { a.killed = true; c.appExited(a, nil); return nil })
	close(f.hold)
	until(t, c, "the late session closed", func() bool { _, n := f.last(svc.NFCSEClose); return n == 1 })
	cl, _ := f.last(svc.NFCSEClose)
	var got answer
	_ = c.onLoop(func() error { got = r; return nil })
	if cl.App != a.M.ID || cl.Session == "" || got.err == nil || got.err.Error() != ui.ErrSEClosed {
		t.Fatalf("the session opened after the app ended: closed %+v, the app told %v", cl, got.err)
	}
	if _, n := f.last(svc.NFCSEEnd); n != 1 {
		t.Fatalf("se.end %d times", n)
	}
}

// txRig is the Shell subscribed to phone-nfcd's events, with its secure
// element faked by f.
func txRig(t *testing.T, f *fakeSE) (*Core, *fakeProc) {
	c := loopCore(t, t.TempDir())
	p := startFakeProc(t, c.nfcSock(), f.handle)
	until(t, c, "the NFC subscription", func() bool { return c.nfc.up && p.was(wire.Subscribe) })
	return c, p
}

// seCardApp is an app whose card is in the secure element reader (""
// eSE1) as aid.
func seCardApp(id, card, reader, aid string) *App {
	a := seApp(id, aid)
	a.M.Permissions = append(a.M.Permissions, ui.PermNFC)
	a.M.NFC = []ui.NFCCard{{ID: card, Category: ui.NFCOther, Description: card, AIDs: []string{aid}, SE: true, SEReader: reader}}
	return a
}

// heard keeps the transactions each app was sent.
type heard map[*App][]ui.NFCTransaction

func (h heard) drain(apps ...*App) {
	for _, a := range apps {
		for len(a.out) > 0 {
			if o := <-a.out; o.m.T == ui.MsgEvent && o.m.Event == ui.EventNFCTransaction {
				var tx ui.NFCTransaction
				_ = json.Unmarshal([]byte(o.m.Value), &tx)
				h[a] = append(h[a], tx)
			}
		}
	}
}

// What an applet in the element told it did for a reader goes to the app
// whose card it is, if the element's rules give the app its events: not
// to another app, not for a card, an AID or an element the app does not
// declare (nfcd is not asked of those), not to an app the rules refuse.
func TestSETransactionToTheCardsApp(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	key := strings.ToUpper(hex.EncodeToString(sum[:]))
	f := &fakeSE{ident: map[string]string{}, events: []string{key, ui.SEImageApp + "com.phone.metro"}}
	c, p := txRig(t, f)
	const metroAID, otherAID = "F04D4554524F31", "F0010203040506"
	wallet := seCardApp("com.example.transit", "transit", "", transitSEAID)
	installed(t, wallet, pub)
	metro := seCardApp("com.phone.metro", "metro", ui.SEReaderSIM, metroAID)
	refused := seCardApp("com.phone.refused", "card", "", otherAID)
	_ = c.onLoop(func() error { c.apps = append(c.apps, wallet, metro, refused); return nil })
	tx := func(a *App, card, reader, aid, data string) {
		p.event(svc.NFCEvent{Event: svc.NFCEventTransaction, App: a.M.ID, Card: card, Reader: reader, AID: aid, Data: data})
	}
	tx(wallet, "transit", ui.SEReaderESE, transitSEAID, "C208000000C8000005DC")
	tx(wallet, "metro", ui.SEReaderSIM, metroAID, "01")
	tx(wallet, "transit", ui.SEReaderESE, otherAID, "02")
	tx(wallet, "transit", ui.SEReaderSIM, transitSEAID, "03")
	tx(refused, "card", ui.SEReaderESE, otherAID, "04")
	tx(metro, "metro", ui.SEReaderSIM, metroAID, "05")
	h := heard{}
	until(t, c, "the metro app's transaction", func() bool { h.drain(wallet, metro, refused); return len(h[metro]) > 0 })
	want := ui.NFCTransaction{Card: "transit", Reader: ui.SEReaderESE, AID: transitSEAID, Data: "C208000000C8000005DC"}
	if got := h[wallet]; len(got) != 1 || got[0] != want {
		t.Errorf("the wallet got %+v, want %+v alone", got, want)
	}
	if got := h[metro]; len(got) != 1 || got[0].Data != "05" || got[0].Reader != ui.SEReaderSIM {
		t.Errorf("the metro app got %+v", got)
	}
	if got := h[refused]; len(got) != 0 {
		t.Errorf("an app the rules refuse got %+v", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var asked []svc.NFCSEArgs
	for i, m := range f.asked {
		if m == svc.NFCSEEvents {
			asked = append(asked, f.args[i])
		}
	}
	if len(asked) != 3 || asked[0] != (svc.NFCSEArgs{App: wallet.M.ID, Identity: key, Reader: ui.SEReaderESE, AID: transitSEAID}) ||
		asked[1].Identity != ui.SEImageApp+refused.M.ID || asked[2].Reader != ui.SEReaderSIM {
		t.Errorf("nfcd was asked %+v", asked)
	}
}

// A frozen app gets its transactions at once, to read when it thaws. One
// not running is not started for them: they wait until it next runs, at
// most seTxHeld of them, the oldest dropped first.
func TestSETransactionWhileTheAppSleeps(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	f := &fakeSE{ident: map[string]string{}, events: []string{strings.ToUpper(hex.EncodeToString(sum[:]))}}
	c, p := txRig(t, f)
	wallet := seCardApp("com.example.transit", "transit", "", transitSEAID)
	installed(t, wallet, pub)
	_ = c.onLoop(func() error { wallet.frozen = true; c.apps = append(c.apps, wallet); return nil })
	tx := func(n int) {
		p.event(svc.NFCEvent{Event: svc.NFCEventTransaction, App: wallet.M.ID, Card: "transit", Reader: ui.SEReaderESE,
			AID: transitSEAID, Data: fmt.Sprintf("%02X", n)})
	}
	h := heard{}
	tx(0)
	until(t, c, "the frozen app's transaction", func() bool { h.drain(wallet); return len(h[wallet]) == 1 })

	_ = c.onLoop(func() error { wallet.running, wallet.ready, wallet.frozen = false, false, false; return nil })
	for n := 1; n <= seTxHeld+2; n++ {
		tx(n)
	}
	var held []ui.NFCTransaction
	until(t, c, "the transactions held", func() bool {
		held = nil
		for _, m := range wallet.pushQ {
			var v ui.NFCTransaction
			_ = json.Unmarshal([]byte(m.Value), &v)
			held = append(held, v)
		}
		return len(held) > 0 && held[len(held)-1].Data == fmt.Sprintf("%02X", seTxHeld+2)
	})
	if len(held) != seTxHeld || held[0].Data != "03" {
		t.Fatalf("held %d transactions, the first %+v: want %d from 03", len(held), held[0], seTxHeld)
	}
	_ = c.onLoop(func() error {
		if wallet.running {
			t.Error("the app was started for its transactions")
		}
		wallet.running, wallet.ready = true, true
		c.flushPush(wallet)
		return nil
	})
	h = heard{}
	h.drain(wallet)
	if got := h[wallet]; len(got) != seTxHeld || got[0].Data != "03" || got[seTxHeld-1].Data != fmt.Sprintf("%02X", seTxHeld+2) {
		t.Fatalf("the app, started, got %d transactions: %+v", len(got), got)
	}
}

// nfcd hears whether the Shell's clock is set, which it stamps on each
// transaction: with the policy, and again as soon as the time is set, not
// at the next housekeeping (5 s away with the screen off, none while the
// phone sleeps, when a gate may still wake it).
func TestNFCPolicySaysWhetherTheClockIsSet(t *testing.T) {
	f := &fakeSE{ident: map[string]string{}}
	c, _ := txRig(t, f)
	told := func(want bool) {
		t.Helper()
		until(t, c, fmt.Sprintf("nfcd told the clock is set: %v", want), func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return len(f.policies) > 0 && f.policies[len(f.policies)-1].ClockKnown == want
		})
	}
	told(true)
	_ = c.onLoop(func() error { c.locale.clockUnknown = "no offset kept yet"; c.syncNFC(); return nil })
	told(false)
	if err := c.onLoop(func() error {
		c.clockKnown("ntp")
		if !strings.Contains(c.nfc.sent, `"clock_known":true`) {
			return fmt.Errorf("the clock known, the policy going to nfcd is still %s", c.nfc.sent)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	told(true)
}

// A transaction keeps when nfcd heard of it and whether the clock was set
// then: one held while its app did not run says so when the app next
// starts, hours later on the Shell's clock.
func TestSETransactionKeepsItsTime(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	f := &fakeSE{ident: map[string]string{}, events: []string{strings.ToUpper(hex.EncodeToString(sum[:]))}}
	c, p := txRig(t, f)
	wallet := seCardApp("com.example.transit", "transit", "", transitSEAID)
	installed(t, wallet, pub)
	_ = c.onLoop(func() error { c.apps = append(c.apps, wallet); return nil })
	gate := time.Date(2026, 12, 16, 7, 40, 0, 0, time.UTC)
	var want []ui.NFCTransaction
	tx := func(n int, set bool) {
		v := ui.NFCTransaction{Card: "transit", Reader: ui.SEReaderESE, AID: transitSEAID, Data: fmt.Sprintf("%02X", n),
			At: gate.Add(time.Duration(n) * time.Minute).UnixMilli(), ClockSet: set}
		want = append(want, v)
		p.event(svc.NFCEvent{Event: svc.NFCEventTransaction, App: wallet.M.ID, Card: v.Card, Reader: v.Reader, AID: v.AID, Data: v.Data,
			At: v.At, ClockSet: v.ClockSet})
	}
	h := heard{}
	tx(1, true)
	until(t, c, "the running app's transaction", func() bool { h.drain(wallet); return len(h[wallet]) == 1 })

	_ = c.onLoop(func() error { wallet.running, wallet.ready = false, false; return nil })
	tx(2, false)
	tx(3, true)
	until(t, c, "the transactions held", func() bool { return len(wallet.pushQ) == 2 })
	_ = c.onLoop(func() error {
		c.clockSkew += 3 * time.Hour
		wallet.running, wallet.ready = true, true
		c.flushPush(wallet)
		return nil
	})
	h.drain(wallet)
	if got := h[wallet]; !slices.Equal(got, want) {
		t.Fatalf("the app got\n %+v\nwant\n %+v", got, want)
	}
}
