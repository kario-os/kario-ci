package main

import (
	"encoding/binary"
	"os"
	"os/user"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/wire"
)

// The host runs the counter on its socket in the run directory, for an
// element's applet as an INSTALL makes it: personalised by the TSM's
// data, debited by a reader.
func TestServe(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	go func() { t.Log(serve(dir, me.Username)) }()
	sock := filepath.Join(dir, testhost.Socket)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no socket")
		}
	}
	a := (&se.AppletHost{Path: sock}).Code(testhost.Kind)()
	if r := a.(se.Personalizer).StoreData(testhost.Service.Data, true); nfc.SW(r) != 0x9000 {
		t.Fatalf("STORE DATA: % X", r)
	}
	if r := a.Process(nfc.Debit(200, 7), true); nfc.SW(r) != 0x9000 || binary.BigEndian.Uint32(r) != 300 {
		t.Fatalf("a reader's debit: % X", r)
	}
	if st := string(a.(se.Stateful).State()); st != `{"balance":300,"debits":1}` {
		t.Fatalf("the state: %s", st)
	}
	if err := serve(dir, "no-such-user-here"); err == nil {
		t.Fatal("served for a user there is not")
	}
}

// Root, its own user and the element's call; anyone else, and a peer the
// kernel would not tell, is refused.
func TestCallers(t *testing.T) {
	gate := callers(4242)
	for _, c := range []struct {
		peer *wire.Peer
		ok   bool
	}{
		{nil, false},
		{&wire.Peer{UID: 0}, true},
		{&wire.Peer{UID: 4242}, true},
		{&wire.Peer{UID: uint32(os.Getuid())}, true},
		{&wire.Peer{UID: 4243}, os.Getuid() == 4243},
	} {
		if err := gate(c.peer, se.AppletMethod, nil); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.peer, err)
		}
	}
}
