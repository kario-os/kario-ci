package main

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// sealJS shows on its page what an action's seal or unseal gave: the
// sealed text, what opened (bytes as numbers), or the refusal, "gone:"
// where phone.sealGone says so. Its raw action calls the bridge past
// phone.*, with arguments of its own.
var sealJS = `
function show(pg, what) {
  return function (x) {
    let text;
    if (x instanceof Error) {
      text = (phone.sealGone(x) ? "gone: " : "refused: ") + x.message;
    } else if (x instanceof Uint8Array) {
      text = Array.from(x).join(",");
    } else if (typeof x === "string") {
      text = x;
    } else {
      text = JSON.stringify(x);
    }
    pg.setData({ said: what + " " + text });
  };
}
Page("index", {
  data: { said: "ready" },
  render: function () { return [ui.text(this.data.said)]; },
  onAction: function (e) {
    let p;
    if (e.action === "seal") {
      p = phone.seal("token", e.value);
    } else if (e.action === "unseal") {
      p = phone.unsealText("token", e.value);
    } else if (e.action === "bytes") {
      p = phone.seal("bytes", new Uint8Array([0, 255, 7])).then(function (s) { return phone.unseal("bytes", s); });
    } else if (e.action === "big") {
      p = phone.seal("token", new Uint8Array(` + strconv.Itoa(ui.SealMax+1) + `));
    } else if (e.action === "number") {
      p = phone.seal("token", 5);
    } else {
      const r = JSON.parse(e.value);
      p = import("kario").then(function (k) { return k.call(r.cap, r.args); });
    }
    p.then(show(this, e.node || e.action), show(this, e.node || e.action));
  },
});`

// keystore answers the host's next request, keystore.seal or
// keystore.unseal from origin, as the Shell's broker does: in ks, for the
// host itself or, with an origin, for "<host>/<origin>". Its arguments
// must be the call's own and nothing else. It returns what it sealed.
func (s *shell) keystore(ks *keystore.Store, origin string) string {
	s.t.Helper()
	m := s.expect(ui.MsgReq)
	if m.Origin != origin {
		s.t.Fatalf("%s from %q, want %q", m.Cap, m.Origin, origin)
	}
	app := testHostID
	if origin != "" {
		app += "/" + origin
	}
	var args, res any
	var err error
	sealed := ""
	switch m.Cap {
	case ui.CapKeySeal:
		var a ui.SealArgs
		_ = json.Unmarshal(m.Args, &a)
		plain, _ := base64.StdEncoding.DecodeString(a.Data)
		sealed, err = ks.Seal(app, a.Purpose, plain)
		args, res = a, ui.SealRes{Sealed: sealed}
	case ui.CapKeyUnseal:
		var a ui.UnsealArgs
		_ = json.Unmarshal(m.Args, &a)
		var plain []byte
		plain, err = ks.Unseal(app, a.Purpose, a.Sealed)
		args, res = a, ui.UnsealRes{Data: base64.StdEncoding.EncodeToString(plain)}
	default:
		s.t.Fatalf("a request for %s", m.Cap)
	}
	if want, _ := json.Marshal(args); string(m.Args) != string(want) {
		s.t.Fatalf("%s's arguments %s, want %s", m.Cap, m.Args, want)
	}
	refusal := ""
	if err != nil {
		refusal = err.Error()
	}
	s.reply(m.Req, res, refusal)
	return sealed
}

// phone.seal and phone.unseal (22-developer-api.md §4.1) reach the Shell
// as keystore.seal and keystore.unseal with the program's name as origin
// and only the purpose and the data of its arguments: in the keystore,
// the program's own identity. What program a sealed opens for a alone:
// program b, naming a in its arguments or not, and the host as itself get
// ErrSealInvalid; once the host's keys are cleared (its uninstall) a gets
// ErrSealGone, which phone.sealGone tells apart. A program without the
// "keystore" permission, and arguments the keystore would refuse, stop at
// the host.
func TestSealForTheProgramOnly(t *testing.T) {
	ks, err := keystore.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := startHost(t, jsProgram(t, "a", sealJS, ui.PermKeystore), jsProgram(t, "b", sealJS, ui.PermKeystore), jsProgram(t, "c", sealJS))
	a := s.open("a")
	s.act(a.ID, "", "seal", "caf\u00e9")
	sealed := s.keystore(ks, "a")
	s.page("seal " + sealed)
	s.act(a.ID, "", "unseal", sealed)
	s.keystore(ks, "a")
	s.page("unseal caf\u00e9")
	s.act(a.ID, "", "bytes", "")
	s.keystore(ks, "a")
	s.keystore(ks, "a")
	s.page("bytes 0,255,7")

	host := make(chan error, 1)
	go func() {
		_, err := s.h.app.Unseal("token", sealed)
		host <- err
	}()
	s.keystore(ks, "")
	if err := <-host; sdk.Reason(err) != ui.ErrSealInvalid {
		t.Errorf("the host as itself unsealed the program's: %v", err)
	}

	reqs := s.count(ui.MsgReq)
	raw := func(capName string, args any) string {
		v, _ := json.Marshal(map[string]any{"cap": capName, "args": args})
		return string(v)
	}
	tooBig := keystore.CheckSeal("token", ui.SealMax+1).Error()
	badPurpose := keystore.CheckSeal("", 0).Error()
	for _, tc := range []struct{ node, action, value, want string }{
		{"big", "big", "", tooBig},
		{"number", "number", "", "seal: the data is a string or bytes"},
		{"over", "raw", raw(bridgeSeal, ui.SealArgs{Purpose: "token", Data: base64.StdEncoding.EncodeToString(make([]byte, ui.SealMax+1))}), tooBig},
		{"text", "raw", raw(bridgeSeal, ui.SealArgs{Purpose: "token", Data: "!!"}), "data: not base64"},
		{"empty", "raw", raw(bridgeSeal, ui.SealArgs{}), badPurpose},
		{"long", "raw", raw(bridgeUnseal, ui.UnsealArgs{Purpose: strings.Repeat("p", ui.SealPurposeMax+1), Sealed: sealed}), badPurpose},
		{"typed", "raw", raw(bridgeSeal, map[string]any{"purpose": "token", "data": 5}), "seal: the purpose and the data are strings"},
	} {
		s.act(a.ID, tc.node, tc.action, tc.value)
		s.page(tc.node + " refused: " + tc.want)
	}
	c := s.open("c")
	s.act(c.ID, "", "seal", "x")
	s.page("seal refused: permission not declared by mini-program: " + ui.PermKeystore)
	if n := s.count(ui.MsgReq); n != reqs {
		t.Fatalf("%d requests reached the Shell", n-reqs)
	}

	b := s.open("b")
	s.act(b.ID, "", "unseal", sealed)
	s.keystore(ks, "b")
	s.page("unseal refused: " + ui.ErrSealInvalid)
	s.act(b.ID, "as-a", "raw", raw(bridgeUnseal, map[string]string{"purpose": "token", "sealed": sealed, "origin": "a", "app": testHostID + "/a"}))
	s.keystore(ks, "b")
	s.page("as-a refused: " + ui.ErrSealInvalid)

	if err := ks.Forget(testHostID); err != nil {
		t.Fatal(err)
	}
	s.act(a.ID, "cleared", "unseal", sealed)
	s.keystore(ks, "a")
	s.page("cleared gone: " + ui.ErrSealGone)
	s.act(a.ID, "again", "seal", "new")
	again := s.keystore(ks, "a")
	s.page("again " + again)
	s.act(a.ID, "reopened", "unseal", again)
	s.keystore(ks, "a")
	s.page("reopened new")
}

// hiddenSealJS seals once it is hidden and opens a page that says how it
// went.
const hiddenSealJS = `
let asked = false;
Page("index", {
  render: function () { return [ui.text("index")]; },
  onHide: function () {
    if (asked) return;
    asked = true;
    const said = function (x) { phone.navigateTo("said", { text: x instanceof Error ? "refused: " + x.message : "sealed" }); };
    phone.seal("token", "late").then(said, said);
  },
});
Page("said", {
  onLoad: function (q) { this.data.text = q.text; },
  render: function () { return [ui.text(this.data.text)]; },
});`

// A program closed and kept warm cannot seal or unseal, as it cannot scan:
// its first seal asks the user about a program not on the screen.
func TestSealRefusedWhileClosed(t *testing.T) {
	s := startHost(t, jsProgram(t, "hid", hiddenSealJS, ui.PermKeystore))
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
			t.Fatal("no answer to the closed program's seal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := s.count(ui.MsgReq); n != reqs {
		t.Fatalf("%d requests of a closed program reached the Shell", n-reqs)
	}
	s.open("hid")
	if said := screenText(s.pushed("mp:hid:said:")); !strings.Contains(said, "refused: "+errHidden) {
		t.Fatalf("the closed program's seal: %s", said)
	}
}
