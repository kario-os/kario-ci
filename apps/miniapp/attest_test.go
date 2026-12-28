package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ui"
)

// attestJS shows on its page what an action's attestation gave: the
// attestation as JSON, or the refusal. Its raw action calls the bridge
// past phone.*, with arguments of its own.
const attestJS = `
Page("index", {
  data: { said: "ready" },
  render: function () { return [ui.text(this.data.said)]; },
  onAction: function (e) {
    const pg = this;
    const what = e.node || e.action;
    let p;
    if (e.action === "attest") {
      p = phone.attest({ nonce: e.value });
    } else if (e.action === "sm2") {
      p = phone.attest({ nonce: e.value, alg: "sm2" });
    } else if (e.action === "number") {
      p = phone.attest({ nonce: 5 });
    } else {
      const r = JSON.parse(e.value);
      p = import("kario").then(function (k) { return k.call(r.cap, r.args); });
    }
    p.then(
      function (a) { pg.setData({ said: what + " " + JSON.stringify(a) }); },
      function (x) { pg.setData({ said: what + " refused: " + x.message }); },
    );
  },
});`

// attests answers the host's next request, attest.get from origin, as the
// Shell's broker and phone-keystored do: in ks, for "<host>/<origin>". Its
// arguments must be want and nothing else.
func (s *shell) attests(ks *keystore.Store, origin string, want ui.AttestArgs) {
	s.t.Helper()
	m := s.expect(ui.MsgReq)
	if m.Cap != ui.CapAttest || m.Origin != origin {
		s.t.Fatalf("%s from %q, want %s from %q", m.Cap, m.Origin, ui.CapAttest, origin)
	}
	if args, _ := json.Marshal(want); string(m.Args) != string(args) {
		s.t.Fatalf("%s's arguments %s, want %s", m.Cap, m.Args, args)
	}
	a, err := ks.Attest(testHostID+"/"+origin, want.Nonce, want.Alg)
	if err != nil {
		s.reply(m.Req, nil, err.Error())
		return
	}
	s.reply(m.Req, a, "")
}

// attested waits for the page that shows what's attestation and returns
// it as the program got it.
func (s *shell) attested(what string) ui.Attestation {
	s.t.Helper()
	sc := s.page(what + " {")
	var a ui.Attestation
	raw, ok := strings.CutPrefix(sc.Body[0].Text, what+" ")
	if !ok || json.Unmarshal([]byte(raw), &a) != nil {
		s.t.Fatalf("%s: the page says %q", what, sc.Body[0].Text)
	}
	return a
}

// phone.attest (22-developer-api.md §4.1, §9.5) reaches the Shell as
// attest.get with the program's name as origin and only the nonce and the
// algorithm of its arguments, the nonce as the program gave it: the system
// attests the program's own identity, "<host>/<name>", and its server
// checks that with keystore.VerifyAttestation. a's attestation passes as
// a's of its nonce only, never as b's or the host's, and b's is b's alone.
// The system's refusal reaches the program as it is. A program without the
// "attest" permission, and a nonce the keystore would refuse, stop at the
// host.
func TestAttestForTheProgramOnly(t *testing.T) {
	dir := t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := keystore.LoadRootPub(keystore.RootPubPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	s := startHost(t, jsProgram(t, "a", attestJS, ui.PermAttest), jsProgram(t, "b", attestJS, ui.PermAttest), jsProgram(t, "c", attestJS, ui.PermKeystore))
	const nonce = " n-1 caf\u00e9 \u6668\u5149 <&> "
	a := s.open("a")
	s.act(a.ID, "", "attest", nonce)
	s.attests(ks, "a", ui.AttestArgs{Nonce: nonce})
	got := s.attested("attest")
	if got.AppID != testHostID+"/a" || got.Nonce != nonce {
		t.Fatalf("a got the attestation of %q for %q", got.AppID, got.Nonce)
	}
	if err := keystore.VerifyAttestation(root, &got, testHostID+"/a", nonce); err != nil {
		t.Fatalf("a's attestation is not a's: %v", err)
	}
	for _, tc := range []struct{ app, nonce string }{
		{testHostID + "/a", "n-2"},
		{testHostID + "/b", nonce},
		{testHostID, nonce},
	} {
		if keystore.VerifyAttestation(root, &got, tc.app, tc.nonce) == nil {
			t.Errorf("a's attestation passed as %s's of %q", tc.app, tc.nonce)
		}
	}

	s.act(a.ID, "", "sm2", "n-sm2")
	s.attests(ks, "a", ui.AttestArgs{Nonce: "n-sm2", Alg: keystore.AlgSM2})
	if sm2 := s.attested("sm2"); sm2.Alg != keystore.AlgSM2 || keystore.VerifyAttestation(root, &sm2, testHostID+"/a", "n-sm2") != nil {
		t.Errorf("a's SM2 attestation: %+v", sm2)
	}
	raw := func(args any) string {
		v, _ := json.Marshal(map[string]any{"cap": bridgeAttest, "args": args})
		return string(v)
	}
	s.act(a.ID, "as-b", "raw", raw(map[string]string{"nonce": "n-3", "origin": "b", "app": testHostID + "/b"}))
	s.attests(ks, "a", ui.AttestArgs{Nonce: "n-3"})
	if asB := s.attested("as-b"); keystore.VerifyAttestation(root, &asB, testHostID+"/a", "n-3") != nil {
		t.Errorf("a naming b in its arguments got %s's attestation", asB.AppID)
	}
	s.act(a.ID, "p256", "raw", raw(ui.AttestArgs{Nonce: "n-4", Alg: "P-256"}))
	s.attests(ks, "a", ui.AttestArgs{Nonce: "n-4", Alg: "P-256"})
	s.page(`p256 refused: unknown key algorithm "P-256"`)

	reqs := s.count(ui.MsgReq)
	for _, tc := range []struct{ node, action, value, want string }{
		{"bar", "attest", "x|n", keystore.ErrNonceBar.Error()},
		{"number", "number", "", "attest: the nonce is a string"},
		{"typed", "raw", raw(map[string]any{"nonce": 5}), "attest: the nonce and the algorithm are strings"},
	} {
		s.act(a.ID, tc.node, tc.action, tc.value)
		s.page(tc.node + " refused: " + tc.want)
	}
	c := s.open("c")
	s.act(c.ID, "", "attest", "n")
	s.page("attest refused: permission not declared by mini-program: " + ui.PermAttest)
	if n := s.count(ui.MsgReq); n != reqs {
		t.Fatalf("%d requests reached the Shell", n-reqs)
	}

	b := s.open("b")
	s.act(b.ID, "", "attest", nonce)
	s.attests(ks, "b", ui.AttestArgs{Nonce: nonce})
	gotB := s.attested("attest")
	if err := keystore.VerifyAttestation(root, &gotB, testHostID+"/b", nonce); err != nil {
		t.Errorf("b's attestation is not b's: %v", err)
	}
	if keystore.VerifyAttestation(root, &gotB, testHostID+"/a", nonce) == nil {
		t.Error("b's attestation passed as a's")
	}
}

// hiddenAttestJS attests once it is hidden and opens a page that says how
// it went.
const hiddenAttestJS = `
let asked = false;
Page("index", {
  render: function () { return [ui.text("index")]; },
  onHide: function () {
    if (asked) return;
    asked = true;
    const said = function (x) { phone.navigateTo("said", { text: x instanceof Error ? "refused: " + x.message : "attested" }); };
    phone.attest({ nonce: "late" }).then(said, said);
  },
});
Page("said", {
  onLoad: function (q) { this.data.text = q.text; },
  render: function () { return [ui.text(this.data.text)]; },
});`

// A program closed and kept warm cannot attest, as it cannot send a
// request with what it got.
func TestAttestRefusedWhileClosed(t *testing.T) {
	s := startHost(t, jsProgram(t, "hid", hiddenAttestJS, ui.PermAttest))
	index := s.open("hid")
	reqs := s.count(ui.MsgReq)
	s.act(index.ID, "", "mp.exit", "")
	s.waitDepth(1)
	// The page the refusal opens goes on the closed program's shelf.
	pages := func() int {
		n := 0
		s.on(func(h *host) { n = h.pageCount(h.progByID("hid")) })
		return n
	}
	deadline := time.Now().Add(wait)
	for pages() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no answer to the closed program's attestation")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := s.count(ui.MsgReq); n != reqs {
		t.Fatalf("%d requests of a closed program reached the Shell", n-reqs)
	}
	s.open("hid")
	if said := screenText(s.pushed("mp:hid:said:")); !strings.Contains(said, "refused: "+errHidden) {
		t.Fatalf("the closed program's attestation: %s", said)
	}
}
