// phone-nfcd owns the NFC controller: it decides which card the phone
// answers a reader as, hands the reader's commands for an app's card to
// the shell (which hands them to the app and its answer back), keeps the
// door cards the phone copied and when each was tapped. Only the shell
// talks to it (30-nfc.md).
//
//	phone-nfcd --run-dir DIR --state-dir DIR [--controller sim|nci:/dev/nxpnfc|netlink[:nfc0]] [--ese spi:/dev/p73|none] [--applet-hosts DIR]
//	phone-nfcd --probe-ese [--ese spi:/dev/p73]
//	phone-nfcd --probe-tag [--controller nci:/dev/nxp-nci]
package nfcd

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for service sockets")
	stateDir := flag.String("state-dir", "/var/lib/phone", "persistent state")
	exe, _ := os.Executable()
	controller := flag.String("controller", "", "sim (simulated readers and cards), nci:<device> (a raw NCI device) or netlink[:<name>] (the kernel's NFC subsystem, reader mode only); the last two not run on hardware yet; by default the board's (share/phone/sku.json), simulated without one (a developer machine)")
	eseSpec := flag.String("ese", "", "spi:<device> (NXP's eSE over its SPI, the p73 driver's node) or none, the eSE1 apps reach behind a raw NCI controller; not run on hardware yet; by default the board's (sku.json nfc_ese)")
	probe := flag.Bool("probe-ese", false, "print the eSE's ATR and its ISD's answer to a SELECT, then exit (with phone-nfcd stopped)")
	probeTags := flag.Bool("probe-tag", false, "read a tag held to the phone within 10 s, print its kind and its NDEF records, then exit (with phone-nfcd stopped)")
	hostDir := flag.String("applet-hosts", "", "the drop-ins naming the processes that run applet kinds of the simulated element (30-nfc.md §6.3.1); by default share/phone/applet-hosts; none behind a real controller")
	flag.Parse()
	log.SetPrefix("phone-nfcd: ")
	share := filepath.Join(filepath.Dir(filepath.Dir(exe)), "share", "phone")
	boardCtl, boardESE := boardNFC(filepath.Join(share, "sku.json"))
	*controller = cmp.Or(*controller, boardCtl)
	*eseSpec = cmp.Or(*eseSpec, boardESE)
	eseDev, viaSPI := strings.CutPrefix(*eseSpec, "spi:")
	if *eseSpec != "" && *eseSpec != "none" && !viaSPI {
		log.Fatalf("--ese %q: spi:<device> or none", *eseSpec)
	}
	openESE := func() *se.T1 {
		return se.NewT1(func() (io.ReadWriteCloser, error) { return se.OpenP73(eseDev) }, se.DefaultWait)
	}
	if *probe {
		if !viaSPI {
			log.Fatal("no eSE over SPI: --ese spi:<device>, or the board's nfc_ese")
		}
		if err := probeESE(openESE(), os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *controller == "" {
		// A board without NFC: nothing to serve, and no failure to restart on.
		log.Print("this board has no NFC controller")
		return
	}
	if *probeTags {
		ctl, _, err := openController(*controller, *runDir)
		if err != nil {
			log.Fatal(err)
		}
		err = probeTag(ctl, 10*time.Second, os.Stdout)
		ctl.Close()
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(*runDir, 0o755); err != nil {
		log.Fatal(err)
	}
	ctl, wake, err := openController(*controller, *runDir)
	if err != nil {
		log.Fatal(err)
	}
	var hub atomic.Pointer[wire.Hub]
	hosts := appletHosts(ctl, cmp.Or(*hostDir, filepath.Join(share, "applet-hosts")), *runDir)
	e := newEngineHosting(ctl, *stateDir, hosts, func(ev svc.NFCEvent) {
		if h := hub.Load(); h != nil {
			h.Broadcast(ev)
		}
	})
	e.wake = wake
	endOnTerm(e)
	e.se.withSIM(filepath.Join(*runDir, svc.TelephonydSock))
	if _, sim := ctl.(*nfc.Sim); viaSPI && !sim {
		e.se.withESE(openESE())
	}
	sock := filepath.Join(*runDir, svc.NfcdSock)
	h, err := wire.ServeHub(sock, func(method string, params json.RawMessage) (any, error) { return e.handle(method, params) })
	if err != nil {
		log.Fatal(err)
	}
	hub.Store(h)
	log.Printf("%s on %s", ctl.Info().Name, sock)
	sdwatch.WatchSteady(e.probe, sdwatch.Steady)
	e.run()
	e.stop()
	log.Fatal("the controller went away")
}

// endOnTerm ends phone-nfcd at SIGTERM (its unit stopping it) by that
// signal, as before, once the controller's wake-up is given back.
func endOnTerm(e *engine) {
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		e.stop()
		signal.Reset(syscall.SIGTERM)
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	}()
}

// openController opens the controller spec names, with what makes its
// interrupt a wake-up source or no longer one (a raw NCI controller's;
// nil for the others). The kernel's NFC subsystem it reaches through
// phone-nfcnetlink's socket in runDir, holding no capability and no
// network itself (17-app-sandbox.md §5.8).
func openController(spec, runDir string) (nfc.Controller, func(on bool) error, error) {
	name, kernel := kernelDevice(spec)
	switch {
	case spec == "sim":
		return nfc.NewSim(), nil, nil
	case strings.HasPrefix(spec, "nci:"):
		dev := strings.TrimPrefix(spec, "nci:")
		n, err := nfc.OpenNCI(dev)
		if err != nil {
			return nil, nil, err
		}
		return n, func(on bool) error { return nfc.WakeSource(dev, on) }, nil
	case kernel:
		k, err := nfc.OpenKernelRelay(filepath.Join(runDir, svc.NfcNetlinkSock), name)
		if err != nil {
			return nil, nil, err
		}
		return k, nil, nil
	}
	return nil, nil, fmt.Errorf("--controller %q: sim, nci:<device> or netlink[:<name>]", spec)
}

// kernelDevice is the kernel NFC device spec names ("" for the first),
// when spec is the kernel's NFC subsystem's (netlink[:<name>]).
func kernelDevice(spec string) (string, bool) {
	if spec != "netlink" && !strings.HasPrefix(spec, "netlink:") {
		return "", false
	}
	return strings.TrimPrefix(strings.TrimPrefix(spec, "netlink"), ":"), true
}

func (e *engine) handle(method string, params json.RawMessage) (any, error) {
	var p struct {
		UID, Card, Session, App, APDU, AID string
		URI, Text, Lang                    string
		Seconds, Balance                   int
		Encrypted, CPU, On                 bool
	}
	_ = json.Unmarshal(params, &p)
	var ra svc.NFCReaderArgs
	_ = json.Unmarshal(params, &ra)
	switch method {
	case svc.NFCSEReaders, svc.NFCSEOpen, svc.NFCSEChannel, svc.NFCSETransmit, svc.NFCSEClose, svc.NFCSEEnd, svc.NFCSEEvents:
		var a svc.NFCSEArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return e.se.handle(method, a)
	case svc.NFCSimSE:
		var a svc.NFCSimSEArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return e.se.sim(a)
	case svc.NFCReaderWait:
		return e.readerWait(ra)
	case svc.NFCReaderExchange:
		return e.readerExchange(ra)
	case svc.NFCSimTap:
		var a svc.NFCTapArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return e.tap(a)
	case svc.NFCSimCard:
		sim, ok := e.ctl.(*nfc.Sim)
		if !ok {
			return nil, errors.New("not the simulated controller")
		}
		if p.UID == "" {
			sim.Hold(nil)
			return map[string]bool{"ok": true}, nil
		}
		uid, err := hex.DecodeString(p.UID)
		if err != nil || len(uid) < 4 {
			return nil, errors.New("a UID in hex")
		}
		t := &nfc.Tag{UID: uid, ATQA: [2]byte{0x04, 0x00}, SAK: 0x08, Encrypted: p.Encrypted}
		if p.CPU || p.AID != "" {
			t.SAK, t.ISODep, t.ATQA = 0x20, true, [2]byte{0x08, 0x00}
		}
		var applet nfc.Applet
		if p.AID != "" {
			aid, err := ui.ParseAID(p.AID)
			if err != nil {
				return nil, err
			}
			applet = nfc.TransitApplet{AID: aid, Balance: p.Balance}
		}
		if p.URI != "" || p.Text != "" {
			// A tag with an NDEF message: an NTAG213, or with cpu a Type 4 tag.
			var rs []nfc.Record
			if p.URI != "" {
				rs = append(rs, nfc.URIRecord(p.URI))
			}
			if p.Text != "" {
				rs = append(rs, nfc.TextRecord(cmp.Or(p.Lang, "en"), p.Text))
			}
			msg := nfc.EncodeNDEF(rs)
			switch {
			case p.CPU:
				applet = &nfc.Type4Tag{NDEF: msg}
			case len(msg) > 140:
				return nil, errors.New("an NTAG213 holds an NDEF message of 140 bytes at most")
			default:
				t.SAK, t.ATQA = 0x00, [2]byte{0x44, 0x00}
				applet = nfc.NewType2Tag(uid, msg)
			}
		}
		sim.HoldApplet(t, applet)
		return map[string]bool{"ok": true}, nil
	case svc.NFCSet:
		var a ui.NFCSetArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if a.Key == ui.NFCSetRead {
			r := e.readDoor(time.Duration(min(max(a.Seconds, 1), 60)) * time.Second)
			e.mu.Lock()
			defer e.mu.Unlock()
			st := e.stateRes()
			st.Read = &r
			return st, nil
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if err := e.set(a); err != nil {
			return nil, err
		}
		return e.stateRes(), nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch method {
	case svc.NFCState:
		return e.stateRes(), nil
	case svc.NFCPolicy:
		var a svc.NFCPolicyArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		e.setPolicy(a)
		return map[string]bool{"ok": true}, nil
	case svc.NFCPresent:
		return map[string]bool{"ok": true}, e.present(p.Card, time.Duration(p.Seconds)*time.Second)
	case svc.NFCReply:
		return map[string]bool{"ok": true}, e.reply(p.Session, p.App, p.APDU)
	case svc.NFCForget:
		return map[string]bool{"ok": true}, e.forget(p.App)
	case svc.NFCReaderOpen:
		return e.readerOpen(ra.App)
	case svc.NFCReaderClose:
		e.readerClose(ra)
		return map[string]bool{"ok": true}, nil
	case svc.NFCSimTags:
		sim, ok := e.ctl.(*nfc.Sim)
		if !ok {
			return nil, errors.New("not the simulated controller")
		}
		sim.SetTags(p.On)
		e.syncTags()
		return map[string]bool{"ok": true}, nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// tap holds the phone to a simulated reader and answers once nfcd has
// judged the field.
func (e *engine) tap(a svc.NFCTapArgs) (svc.NFCTapRes, error) {
	sim, ok := e.ctl.(*nfc.Sim)
	if !ok {
		return svc.NFCTapRes{}, errors.New("not the simulated controller")
	}
	var accept [][]byte
	for _, u := range a.Accept {
		b, err := hex.DecodeString(u)
		if err != nil {
			return svc.NFCTapRes{}, fmt.Errorf("UID %q", u)
		}
		accept = append(accept, b)
	}
	var r nfc.Reader
	var script *nfc.ScriptReader
	switch a.Kind {
	case "script":
		s, err := scriptReader(a.Steps)
		if err != nil {
			return svc.NFCTapRes{}, err
		}
		r, script = s, s
	case "door":
		r = nfc.DoorReader{Name: a.Name, Accept: accept}
	case ui.NFCRouteNFCA, ui.NFCRouteISODep, "felica":
		cmd, err := hex.DecodeString(a.Command)
		if err != nil || len(cmd) == 0 {
			return svc.NFCTapRes{}, fmt.Errorf("command %q", a.Command)
		}
		want, err := hex.DecodeString(a.Answer)
		if err != nil || len(want) == 0 {
			return svc.NFCTapRes{}, fmt.Errorf("answer %q", a.Answer)
		}
		if a.Kind != "felica" {
			r = nfc.NativeReader{ISO: a.Kind == ui.NFCRouteISODep, Cmd: cmd, Want: want, Accept: accept}
			break
		}
		_, sc, err := ui.ParseNFCRoute(ui.NFCRouteFeliCa + a.SystemCode)
		if err != nil {
			return svc.NFCTapRes{}, fmt.Errorf("system code %q: four hex digits, not FFFF", a.SystemCode)
		}
		r = nfc.FeliCaReader{SystemCode: sc, Cmd: cmd, Want: want}
	case "gate", "pay":
		aid, err := hex.DecodeString(a.AID)
		if err != nil || len(aid) < 5 {
			return svc.NFCTapRes{}, fmt.Errorf("AID %q", a.AID)
		}
		if a.Kind == "gate" {
			r = nfc.TransitGate{Name: a.Name, AID: aid, Fare: a.Fare}
		} else {
			r = nfc.PaymentTerminal{Name: a.Name, AID: aid, Amount: a.Amount}
		}
	default:
		return svc.NFCTapRes{}, fmt.Errorf("reader kind %q: door, gate, pay, %s, %s, felica or script", a.Kind, ui.NFCRouteNFCA, ui.NFCRouteISODep)
	}
	e.mu.Lock()
	before := e.done
	e.mu.Unlock()
	res := sim.Tap(r, time.Duration(max(a.PatienceMS, 100))*time.Millisecond)
	out := svc.NFCTapRes{OK: res.OK, Note: res.Note}
	if script != nil {
		for _, ans := range script.Answers {
			out.Answers = append(out.Answers, strings.ToUpper(hex.EncodeToString(ans)))
		}
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		e.mu.Lock()
		if e.done > before {
			if e.last != nil {
				out.Card, out.Name = e.last.ID, e.last.Name
			}
			e.mu.Unlock()
			return out, nil
		}
		e.mu.Unlock()
	}
	return out, errors.New("nfcd did not see the field end")
}

// scriptReader is the till a script's steps make (svc.NFCTapArgs' Steps).
func scriptReader(steps []svc.NFCTapStep) (*nfc.ScriptReader, error) {
	if len(steps) == 0 || len(steps) > svc.NFCTapMaxSteps {
		return nil, fmt.Errorf("a script of 1 to %d steps", svc.NFCTapMaxSteps)
	}
	r := &nfc.ScriptReader{}
	for i, s := range steps {
		cmd, err := hex.DecodeString(s.APDU)
		switch {
		case err != nil || len(cmd) < 4 || len(cmd) > 4096:
			return nil, fmt.Errorf("step %d: command %q: 4 to 4096 bytes in hex", i+1, s.APDU)
		case i == 0 && nfc.SelectAID(cmd) == nil:
			return nil, fmt.Errorf("step 1: %s is not a SELECT by AID", s.APDU)
		}
		if err := nfc.CheckWant(s.Want); err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		r.Steps = append(r.Steps, nfc.ScriptStep{Cmd: cmd, Want: s.Want})
	}
	return r, nil
}

// boardNFC is what the board says of NFC in sku.json: its controller (""
// for none; no sku.json is a developer machine, simulated) and its eSE's
// SPI device (nfc_ese, spi:<device>; "" for none).
func boardNFC(path string) (controller, ese string) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "sim", ""
	}
	var sku struct {
		NFC string `json:"nfc"`
		ESE string `json:"nfc_ese"`
	}
	if err != nil || json.Unmarshal(raw, &sku) != nil {
		return "", ""
	}
	return sku.NFC, sku.ESE
}
