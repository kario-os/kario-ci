// Transit SE Sample, a sample third-party app whose transit card is in the
// secure element (30-nfc.md §10). Its manifest declares the card with se:
// true: the NFC controller routes the card's AID to the element, whose
// purse applet answers a gate by itself, the app running or not, the
// screen off. The app reads the balance and tops the purse up through
// se.* (the Open Mobile API's readers, sessions and logical channels),
// which reach the applet only for an AID its manifest declares (se_aids)
// and only if the element's own access rules name the app (an installed
// app by its developer key's hash). A real purse takes a top-up only under
// the card issuer's keys, from its server; the simulated element's demo
// purse takes any. A skeleton.
package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// aid is the purse applet's, as the manifest declares it.
const aid = "F04B4152494F5345"

// The purse's commands (the simplified transit flow of the simulated
// element, no keys): GET BALANCE, and CREDIT of 4-byte big-endian cents.
var getBalance = []byte{0x80, 0x5C, 0x00, 0x02, 0x04}

func credit(cents int) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{0x80, 0x52, 0x00, 0x00, 0x04}, uint32(cents)), 0x04)
}

func main() {
	log.SetFlags(0)
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	// session and channel: the session to the element and the logical
	// channel to the purse while the app is in front ("" for none): an
	// element has few logical channels, and the gates need none of the
	// app's; balance in cents, -1 not read; why: the last refusal.
	session, channel, balance, why := "", "", -1, ""
	closeSession := func() {
		if session == "" {
			return
		}
		err := app.Call(ui.CapSEClose, ui.SECloseArgs{Session: session}, nil)
		session, channel = "", ""
		if err != nil {
			log.Printf("setransit: session not closed: %v", err)
			return
		}
		log.Printf("setransit: session closed")
	}
	connect := func() error {
		closeSession()
		var readers []ui.SEReader
		if err := app.Call(ui.CapSEReaders, nil, &readers); err != nil {
			return err
		}
		if len(readers) == 0 {
			return errors.New(tr.T("This phone has no secure element"))
		}
		var s ui.SESession
		if err := app.Call(ui.CapSEOpen, ui.SEOpenArgs{Reader: readers[0].Name}, &s); err != nil {
			return err
		}
		session = s.Session
		var c ui.SEChannel
		if err := app.Call(ui.CapSEChannel, ui.SEChannelArgs{Session: s.Session, AID: aid}, &c); err != nil {
			closeSession()
			return err
		}
		channel = c.Channel
		return nil
	}
	// send has the purse answer cmd with its balance, on a channel opened
	// first, or again when the old one is gone (phone-nfcd restarted).
	send := func(cmd []byte) error {
		var r ui.SETransmitRes
		err := errors.New(ui.ErrSEClosed)
		for try := 0; try < 2 && err != nil && sdk.Reason(err) == ui.ErrSEClosed; try++ {
			if channel == "" {
				if err = connect(); err != nil {
					return err
				}
			}
			if err = app.Call(ui.CapSETransmit, ui.SETransmitArgs{Channel: channel, APDU: hex.EncodeToString(cmd)}, &r); err != nil {
				channel = ""
			}
		}
		if err != nil {
			return err
		}
		b, _ := hex.DecodeString(r.APDU)
		if len(b) != 6 || b[4] != 0x90 || b[5] != 0x00 {
			return errors.New(tr.T("the card answered %X", b))
		}
		balance = int(binary.BigEndian.Uint32(b))
		return nil
	}
	screen := func() ui.Screen {
		s := ui.Screen{ID: "main", Title: tr.T("Transit SE Sample"), Actions: []ui.Action{
			{ID: "topup", Label: tr.T("Top up ¥10"), Key: "t"},
			{ID: "read", Label: tr.T("Read the balance"), Key: "r"},
		}}
		if balance >= 0 {
			s.Body = append(s.Body, sdk.Styled(ui.StyleAccent, tr.T("Balance ¥%d.%02d", balance/100, balance%100)))
		} else {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Balance not read")))
		}
		if why != "" {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Refused: %s", why)))
		}
		s.Body = append(s.Body, sdk.Text(tr.T("The card is in the secure element: gates take it with the screen off, this app closed")))
		return s
	}
	run := func(cmd []byte) {
		why = ""
		if err := send(cmd); err != nil {
			why = sdk.Reason(err)
			log.Printf("setransit: %v", err)
		}
	}
	app.OnStart = func(string) {
		run(getBalance)
		app.Reset(screen())
	}
	app.OnLifecycle = func(state string) {
		if state != ui.StateForeground {
			closeSession()
		}
	}
	app.OnAction = func(e sdk.ActionEvent) {
		switch e.Action {
		case "topup":
			run(credit(1000))
		case "read":
			run(getBalance)
		}
		app.Update(screen())
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
