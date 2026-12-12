package shell

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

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

// seIdentity is the app as the element's access rules name it: an
// installed app by the SHA-256 of its developer's key in hex, the key
// every update of it must be signed with (as SEAC names an app by the
// hash of its signing certificate); an app of the system image, which has
// no developer key and whose ID no installed app can take, by
// ui.SEImageApp and its ID. An installed app's ID alone is only a claim:
// another developer's app may take the ID of one uninstalled, another
// store's in developer mode any. "" when the key is not known.
func (c *Core) seIdentity(a *App) string {
	if !a.M.installed {
		return ui.SEImageApp + a.M.ID
	}
	pub, err := base64.StdEncoding.DecodeString(readInstallRecord(a.M.dir).DevPub)
	if err != nil || len(pub) == 0 {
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
