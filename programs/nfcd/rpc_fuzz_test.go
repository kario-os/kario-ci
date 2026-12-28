package nfcd

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire/rpcfuzz"
)

var rpcMethods = []string{svc.NFCState, svc.NFCPolicy, svc.NFCSet, svc.NFCPresent, svc.NFCReply, svc.NFCReaderOpen,
	svc.NFCReaderWait, svc.NFCReaderExchange, svc.NFCReaderClose, svc.NFCSimCard, svc.NFCForget, svc.NFCSimTags,
	svc.NFCSEReaders, svc.NFCSEOpen, svc.NFCSEChannel, svc.NFCSETransmit, svc.NFCSEClose, svc.NFCSEEnd, svc.NFCSimSE,
	svc.NFCSEEvents}

// FuzzRPC is what the Shell, or what took its place, writes on nfcd.sock:
// the policy and the apps' cards, settings, reader sessions, the
// simulated cards, looking for tags and the apps' sessions to the secure
// element, on the simulated controller.
// sim.tap is answered without running: the simulated reader polls in real
// time (0.6 s).
func FuzzRPC(f *testing.F) {
	pick := func(method string, params any) string { return rpcfuzz.Pick(rpcMethods, method, params) }
	policy := svc.NFCPolicyArgs{ScreenOn: true, Foreground: "com.example.wallet", ZoneOffset: 8 * 3600, Cards: []svc.NFCAppCard{
		{App: "com.example.wallet", AppName: "Wallet", Card: "transit", Name: "Metro", Category: "transit", AIDs: []string{transitAID}, Express: true},
		{App: "com.example.wallet", AppName: "Wallet", Card: "pay", Name: "Pay", Category: "payment", AIDs: []string{payAID}, RequiresUnlock: true}},
		DaysOff: []string{"2026-10-01"}, Workdays: []string{"2026-09-28"}}
	rpcfuzz.Seed(f,
		rpcfuzz.Line(1, svc.NFCPolicy, policy),
		rpcfuzz.Line(2, svc.NFCState, nil),
		rpcfuzz.Line(3, svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPayment, App: "com.example.wallet"}),
		rpcfuzz.Line(4, svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetExpress, Card: "com.example.wallet/transit"}),
		rpcfuzz.Line(5, svc.NFCPresent, map[string]any{"card": "com.example.wallet/pay", "seconds": 30}),
		rpcfuzz.Line(6, svc.NFCReply, map[string]string{"session": "f1", "app": "com.example.wallet", "apdu": "9000"}),
		rpcfuzz.Line(7, svc.NFCForget, map[string]string{"app": "com.example.wallet"}))
	rpcfuzz.Seed(f,
		pick(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3", "encrypted": false}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetRead, Seconds: 2}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetAddDoor, Name: "Office"}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetRename, Card: "door1", Name: "Home"}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetMove, Card: "door1", By: -1}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetLocked, Card: "door1", On: true}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetPowerOff, Card: "door1", On: true}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetDelete, Card: "door1"}),
		pick(svc.NFCSet, ui.NFCSetArgs{Key: ui.NFCSetCancelRead}))
	rpcfuzz.Seed(f,
		pick(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3D4E5F6", "aid": transitAID, "balance": 1500}),
		pick(svc.NFCReaderOpen, svc.NFCReaderArgs{App: "com.example.reader"}),
		pick(svc.NFCReaderWait, svc.NFCReaderArgs{Session: "r1", App: "com.example.reader", Seconds: 5}),
		pick(svc.NFCReaderExchange, svc.NFCReaderArgs{Session: "r1", App: "com.example.reader", APDU: "00A4040006" + transitAID}),
		pick(svc.NFCReaderExchange, svc.NFCReaderArgs{Session: "r1", App: "com.example.reader", APDU: "805C000204"}),
		pick(svc.NFCReaderClose, svc.NFCReaderArgs{Session: "r1", App: "com.example.reader"}),
		pick(svc.NFCSimCard, map[string]any{}))
	rpcfuzz.Seed(f,
		pick(svc.NFCPolicy, policy),
		pick(svc.NFCSimTags, map[string]bool{"on": true}),
		pick(svc.NFCSimCard, map[string]any{"uid": "04A1B2C3", "encrypted": false}),
		pick(svc.NFCState, nil),
		pick(svc.NFCReaderOpen, svc.NFCReaderArgs{App: "com.example.reader"}),
		pick(svc.NFCReaderClose, svc.NFCReaderArgs{Session: "r1", App: "com.example.reader"}),
		pick(svc.NFCPolicy, svc.NFCPolicyArgs{ScreenOn: true, Locked: true, ZoneOffset: 8 * 3600}),
		pick(svc.NFCSimTags, map[string]bool{"on": false}))
	se := func(a svc.NFCSEArgs) svc.NFCSEArgs {
		a.App = "com.example.wallet"
		return a
	}
	rpcfuzz.Seed(f,
		pick(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Balance: 500, Allow: []string{walletKey}}),
		pick(svc.NFCSEReaders, se(svc.NFCSEArgs{})),
		pick(svc.NFCSEOpen, se(svc.NFCSEArgs{Identity: walletKey, Reader: "eSE1"})),
		pick(svc.NFCSEChannel, se(svc.NFCSEArgs{Session: "e1", AID: transitAID})),
		pick(svc.NFCSETransmit, se(svc.NFCSEArgs{Channel: "c2", APDU: "805C000204"})),
		pick(svc.NFCSETransmit, se(svc.NFCSEArgs{Channel: "c2", APDU: "8052000004000003E804"})),
		pick(svc.NFCSEClose, se(svc.NFCSEArgs{Channel: "c2"})),
		pick(svc.NFCSEEnd, se(svc.NFCSEArgs{})),
		pick(svc.NFCSEEvents, se(svc.NFCSEArgs{Identity: walletKey, Reader: "eSE1", AID: transitAID})),
		pick(svc.NFCSEEvents, se(svc.NFCSEArgs{Identity: walletKey, Reader: "SIM1", AID: simAID})),
		pick(svc.NFCSimSE, svc.NFCSimSEArgs{AID: transitAID, Remove: true}),
		pick(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Balance: 900, Reader: "SIM1"}),
		pick(svc.NFCSimSE, svc.NFCSimSEArgs{AID: simAID, Read: true, Reader: "SIM2"}),
		pick(svc.NFCSimSE, svc.NFCSimSEArgs{AID: "A000000151000000", Rules: true, Read: true}))
	rpcfuzz.Seed(f,
		`{"id":1,"method":"reader.wait","params":{"session":"r1","seconds":9223372036854775807}}`,
		`{"id":2,"method":"present","params":{"card":"x","seconds":9223372036854775807}}`,
		`{"id":3,"method":"policy","params":{"clock_skew_ms":-9223372036854775808,"zone_offset":2147483647,"days_off":["2026-13-45"]}}`,
		`{"id":4,"method":"set","params":{"key":"move","card":"","by":-9223372036854775808}}`)
	f.Fuzz(func(t *testing.T, data []byte) {
		sim := nfc.NewSim()
		e := newEngine(sim, t.TempDir(), func(svc.NFCEvent) {})
		e.mu.Lock()
		e.idle()
		e.mu.Unlock()
		stop, done := make(chan struct{}), make(chan struct{})
		// The engine's loop (run) without its timer of the time of use.
		go func() {
			defer close(done)
			for {
				select {
				case ev := <-sim.Events():
					e.mu.Lock()
					e.event(ev)
					e.mu.Unlock()
				case <-stop:
					return
				}
			}
		}()
		cancel := func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.reader != nil {
				e.readerEnd(e.reader, "closed")
			}
		}
		h := func(method string, params json.RawMessage) (any, error) {
			if method == svc.NFCSimTap {
				return nil, errors.New("not fuzzed")
			}
			return e.handle(method, params)
		}
		closeAll := func() {
			sim.SetTags(false)
			e.mu.Lock()
			e.syncTags()
			e.mu.Unlock()
			e.tagsIdle()
			close(stop)
			<-done
		}
		rpcfuzz.Run(t, rpcfuzz.Service{Methods: rpcMethods, Handler: h, Cancel: cancel, Close: closeAll}, data)
	})
}
