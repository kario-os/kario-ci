package shell

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The secure element for apps (ui.CapSE*, 30-nfc.md §10). phone-nfcd owns
// the element as it owns the controller that routes readers to it; the
// Shell names the app to it and holds the app to its manifest: a channel
// only to an AID of its se_aids. The element's own access rules decide on
// top, by the app's identity (seIdentity). An app's sessions end when it
// ends (seEnd), and all of them with phone-nfcd's process.

func (b *broker) dispatchSE(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	if m.Origin != "" {
		reply(nil, errors.New("a mini-program cannot reach the secure element"))
		return
	}
	args := svc.NFCSEArgs{App: a.M.ID}
	switch m.Cap {
	case ui.CapSEReaders:
		seCall(c, svc.NFCSEReaders, args, func(out []ui.SEReader, err error) { reply(out, err) })
	case ui.CapSEOpen:
		var p ui.SEOpenArgs
		_ = json.Unmarshal(m.Args, &p)
		args.Reader, args.Identity = p.Reader, c.seIdentity(a)
		if args.Identity == "" {
			reply(nil, errors.New(ui.ErrSEDenied))
			return
		}
		proc := a.proc
		seCall(c, svc.NFCSEOpen, args, func(out ui.SESession, err error) {
			if err == nil && (!a.running || a.proc != proc) {
				// The app ended while nfcd opened it: seEnd ran before.
				args.Session = out.Session
				go func() { _ = c.nfcRPC(svc.NFCSEClose, args, nil) }()
				err = errors.New(ui.ErrSEClosed)
			}
			if err == nil {
				if c.nfc.se == nil {
					c.nfc.se = map[string]bool{}
				}
				c.nfc.se[a.M.ID] = true
			}
			reply(out, err)
		})
	case ui.CapSEChannel:
		var p ui.SEChannelArgs
		_ = json.Unmarshal(m.Args, &p)
		if !seDeclared(a.M, p.AID) {
			c.log.Printf("se: %s asked for %q, which its manifest does not declare", a.M.ID, p.AID)
			reply(nil, errors.New(ui.ErrSEUndeclared))
			return
		}
		args.Session, args.AID = p.Session, p.AID
		seCall(c, svc.NFCSEChannel, args, func(out ui.SEChannel, err error) { reply(out, err) })
	case ui.CapSETransmit:
		var p ui.SETransmitArgs
		_ = json.Unmarshal(m.Args, &p)
		args.Channel, args.APDU = p.Channel, p.APDU
		seCall(c, svc.NFCSETransmit, args, func(out ui.SETransmitRes, err error) { reply(out, err) })
	case ui.CapSEClose:
		var p ui.SECloseArgs
		_ = json.Unmarshal(m.Args, &p)
		args.Session, args.Channel = p.Session, p.Channel
		seCall(c, svc.NFCSEClose, args, func(out map[string]bool, err error) { reply(out, err) })
	default:
		c.capNotServed(a, m, reply)
	}
}

// seCall is an app's request to nfcd's secure element, answered on the
// Shell's loop.
func seCall[T any](c *Core, method string, args svc.NFCSEArgs, done func(T, error)) {
	var out T
	c.nfcCall(method, args, &out, func(err error) { done(out, nfcStopped(err)) })
}

// seDeclared: the manifest's se_aids name aid.
func seDeclared(m *Manifest, aid string) bool {
	b, err := ui.ParseAID(aid)
	if err != nil {
		return false
	}
	for _, s := range m.SEAIDs {
		if d, err := ui.ParseAID(s); err == nil && bytes.Equal(d, b) {
			return true
		}
	}
	return false
}

// imageDevCert is the developer certificate (pkg.DevCert, the dev.cert
// kario package signs with; its Pub alone counts) the build puts beside
// the manifest of an app of the system image whose developer has a key:
// on the read-only system, as an installed app's install record holds
// its key in the state.
const imageDevCert = "dev.cert"

// seIdentity is the app as the element's access rules name it: by the
// SHA-256 of its developer's key in hex, the key every update of it must
// be signed with (as SEAC names an app by the hash of its signing
// certificate). An installed app's key is its install record's; an app
// of the system image's the one its build recorded (imageDevCert), so
// that an issuer's rule for the app reaches it whether the image has it
// or a store installed it. An app of the system image without one, whose
// ID no installed app can take, by ui.SEImageApp and its ID; so too the
// developer's app (kario run), whose directory is the developer's. An
// installed app's ID alone is only a claim: another developer's app may
// take the ID of one uninstalled, another store's in developer mode any.
// "" when the key is not known.
func (c *Core) seIdentity(a *App) string {
	var key string
	switch {
	case a.M.installed:
		key = readInstallRecord(a.M.dir).DevPub
	case c.isDev(a):
		return ui.SEImageApp + a.M.ID
	default:
		raw, err := os.ReadFile(filepath.Join(a.M.dir, imageDevCert))
		if errors.Is(err, fs.ErrNotExist) {
			return ui.SEImageApp + a.M.ID
		}
		var cert pkg.DevCert
		if err != nil || json.Unmarshal(raw, &cert) != nil {
			return ""
		}
		key = cert.Pub
	}
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// SEIdentity is seIdentity of the app id ("" for none): what the card
// issuer's rules name it by (selftest).
func (c *Core) SEIdentity(id string) string {
	if a := c.appByID(id); a != nil {
		return c.seIdentity(a)
	}
	return ""
}

// An applet of an app's card in the secure element told what it did for a
// reader (svc.NFCEventTransaction). The app gets it as "nfc.transaction"
// (Android's ACTION_TRANSACTION_DETECTED) when its manifest declares the
// card in that element with that AID and the element's access rules let
// it have the applet's events (SEAC's NFC event access), which nfcd, the
// element's owner, says (svc.NFCSEEvents). One sender asks, so an app
// gets its transactions in order. An app that runs gets it at once (a
// frozen one reads it when it thaws); one that does not when it next
// starts or comes to the front, never started for it: the element paid
// without it. Either way it says when nfcd heard of it, not when the app
// did.

// seTxWaiting is how many transactions may wait for nfcd's answer,
// seTxHeld how many an app that does not run is held (the oldest go).
const (
	seTxWaiting = 64
	seTxHeld    = 32
)

type seTx struct {
	app  *App
	args svc.NFCSEArgs
	ev   ui.Msg
}

func (c *Core) seTransaction(ev svc.NFCEvent) {
	a := c.appByID(ev.App)
	if a == nil || !a.M.Has(ui.PermNFC) || c.minorHidden(a) || !seCardOf(a.M, ev) {
		c.log.Printf("nfc: a transaction of %s's card %q (%s %s), which the app does not declare: dropped", ev.App, ev.Card, ev.Reader, ev.AID)
		return
	}
	id := c.seIdentity(a)
	if id == "" {
		c.log.Printf("nfc: a transaction of %s's card %q: the app's developer key is not known, dropped", a.M.ID, ev.Card)
		return
	}
	raw, _ := json.Marshal(ui.NFCTransaction{Card: ev.Card, Reader: ev.Reader, AID: ev.AID, Data: ev.Data, At: ev.At, ClockSet: ev.ClockSet})
	t := seTx{app: a, args: svc.NFCSEArgs{App: a.M.ID, Identity: id, Reader: ev.Reader, AID: ev.AID},
		ev: ui.Msg{T: ui.MsgEvent, Event: ui.EventNFCTransaction, Value: string(raw)}}
	select {
	case c.nfc.txs <- t:
	default:
		c.log.Printf("nfc: a transaction of %s's card %q: %d wait for phone-nfcd already, dropped", a.M.ID, ev.Card, seTxWaiting)
	}
}

// seCardOf: the manifest declares the card of the transaction ev in the
// element it came from, with the applet's AID.
func seCardOf(m *Manifest, ev svc.NFCEvent) bool {
	aid, err := ui.ParseAID(ev.AID)
	if err != nil {
		return false
	}
	for _, d := range m.NFC {
		if d.ID != ev.Card || !d.SE || cmp.Or(d.SEReader, ui.SEReaderESE) != ev.Reader {
			continue
		}
		for _, s := range d.AIDs {
			if b, err := ui.ParseAID(s); err == nil && bytes.Equal(b, aid) {
				return true
			}
		}
	}
	return false
}

// seTxChecked hands the app the transaction nfcd said the element's
// rules let it have (err nil).
func (c *Core) seTxChecked(t seTx, err error) {
	a := t.app
	switch {
	case err != nil:
		c.log.Printf("nfc: a transaction of %s's applet %s not handed over: %v", a.M.ID, t.args.AID, err)
		return
	case c.appByID(a.M.ID) != a:
		c.log.Printf("nfc: a transaction of %s's applet %s: the app was removed meanwhile", a.M.ID, t.args.AID)
		return
	case a.running && a.ready && !a.killed:
		a.send(t.ev)
		return
	}
	held := func(m ui.Msg) bool { return m.T == ui.MsgEvent && m.Event == ui.EventNFCTransaction }
	n := 0
	for _, m := range a.pushQ {
		if held(m) {
			n++
		}
	}
	if n >= seTxHeld {
		i := slices.IndexFunc(a.pushQ, held)
		a.pushQ = slices.Delete(a.pushQ, i, i+1)
		c.log.Printf("nfc: %s was held %d transactions already: the oldest dropped", a.M.ID, n)
	}
	a.pushQ = append(a.pushQ, t.ev)
	c.log.Printf("nfc: a transaction of %s's applet %s held until the app runs", a.M.ID, t.args.AID)
}

// seEnd: the app ended, its sessions to the secure element with it.
func (c *Core) seEnd(a *App) {
	if !c.nfc.se[a.M.ID] {
		return
	}
	delete(c.nfc.se, a.M.ID)
	args := svc.NFCSEArgs{App: a.M.ID}
	go func() {
		if err := c.nfcRPC(svc.NFCSEEnd, args, nil); err != nil {
			c.Post(func() { c.log.Printf("se: %s ended, its sessions not: %v", args.App, err) })
		}
	}()
}
