package shell

import (
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/hal/se/tsm"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The test applet host (docs/30 §6.3.1, hal/se/testhost) as the selftest
// drives it: QEMU's images have it, a kind nfcd's simulated eSE1 runs
// outside it, behind phone-applet-testhost.socket.
const appletHostUnit = "phone-applet-testhost"

// appletHostDropIn, appletHostSock: tests point them elsewhere.
var (
	appletHostDropIn = "/usr/share/phone/applet-hosts/" + testhost.DropIn
	appletHostSock   = "/run/phone/" + testhost.Socket
)

// appletHostOff says why there is no test applet host, "" when there is.
func appletHostOff() string {
	if _, err := os.Stat(appletHostDropIn); err != nil {
		return "no test applet host: " + err.Error()
	}
	return systemdOff()
}

// nfcAppletHost stops the host, its socket and its service, as a host
// that crashed and stays down; start listens again and waits for the
// host to answer. The case's end starts it where the case did not
// (appletHostEnd).
func (r *Runner) nfcAppletHost(start bool) error {
	if start {
		r.appletHostDown = false
		return r.appletHostUp()
	}
	r.appletHostDown = true
	if _, said, err := systemctl("stop", appletHostUnit+".socket", appletHostUnit+".service"); err != nil {
		return fmt.Errorf("systemctl stop %s: %v: %s", appletHostUnit, err, said)
	}
	return nil
}

// appletHostUp starts the host's socket and waits for the host to answer
// a SELECT: nfcd's commands wait se.AppletWait, which the program's start
// under emulation may not fit in. The drop-in names the socket in nfcd's
// run directory; a selftest's nfcd has a run directory of its own, so the
// socket unit's is linked there. The link stays: the directory is the
// run's own.
func (r *Runner) appletHostUp() error {
	if err := unitDo("start", appletHostUnit+".socket"); err != nil {
		return err
	}
	link := filepath.Join(r.C.cfg.RunDir, testhost.Socket)
	if _, err := os.Lstat(link); err != nil && r.C.cfg.RunDir != "" && filepath.Clean(link) != filepath.Clean(appletHostSock) {
		if err := os.Symlink(appletHostSock, link); err != nil {
			return err
		}
		r.C.Trace("applet host: %s links to %s", link, appletHostSock)
	}
	wait := r.scaled(20 * time.Second)
	a := (&se.AppletHost{Path: appletHostSock, Wait: wait, Logf: r.C.Trace}).Code(testhost.Kind)()
	if ans := a.Process(nfc.Select(testhost.Service.Applet), false); nfc.SW(ans) != 0x9000 {
		return fmt.Errorf("the test applet host did not answer a SELECT within %v: % X", wait, ans)
	}
	return nil
}

func (r *Runner) appletHostEnd() {
	if r.appletHostDown {
		r.appletHostDown = false
		if err := r.appletHostUp(); err != nil {
			r.C.Trace("applet host: %v", err)
		}
	}
}

// nfcTSM runs the TSM stand-in's job (hal/se/tsm, in the runner) for the
// test host's counter as the applet aidHex in eSE1, the runner relaying
// it through app's se.* session as the app would. The issuer's rule lets
// the app reach the ISD before an install, which first has the host
// answering (appletHostUp); the TSM writes the rules for the service's
// domain and the applet into the element's ARA-M, and a remove takes
// them out, the issuer's after it. The issuer adds the app to the ISD's
// rules it finds and takes only the app out: those of other apps stay
// (Feiqian's phone-paysrv writes its wallet's at its start).
func (r *Runner) nfcTSM(job, app, aidHex string) error {
	c := r.C
	aid, err := ui.ParseAID(aidHex)
	if err != nil {
		return err
	}
	id := c.SEIdentity(app)
	hash, err := hex.DecodeString(id)
	if id == "" || err != nil || len(hash) != 32 {
		return fmt.Errorf("nfc tsm: no app %s with a known developer key", app)
	}
	service := testhost.Service
	service.Applet = aid
	isd := hex.EncodeToString(se.ISDAID)
	issuer := func(remove bool) error {
		var found svc.NFCSimSERes
		if err := c.nfcRPC(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Read: true}, &found); err != nil {
			return err
		}
		allow := slices.DeleteFunc(found.Allow, func(o string) bool { return strings.EqualFold(o, id) })
		if !remove {
			allow = append(allow, id)
		}
		return c.nfcRPC(svc.NFCSimSE, svc.NFCSimSEArgs{AID: isd, Rules: true, Allow: allow}, nil)
	}
	if job == tsm.JobInstall {
		if err := r.appletHostUp(); err != nil {
			return err
		}
		if err := issuer(false); err != nil {
			return err
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: &tsm.Server{ISD: se.TestISDKeys, App: hash, Service: service}}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	me := svc.NFCSEArgs{App: app, Identity: id, Reader: ui.SEReaderESE}
	var s ui.SESession
	if err := c.nfcRPC(svc.NFCSEOpen, me, &s); err != nil {
		return err
	}
	me.Session = s.Session
	defer c.nfcRPC(svc.NFCSEClose, me, nil)
	ctx, cancel := context.WithTimeout(context.Background(), r.scaled(30*time.Second))
	defer cancel()
	if err := tsm.Relay(ctx, http.DefaultClient, "http://"+ln.Addr().String()+"/", job, &seRelay{c: c, me: me, chans: map[string]string{}}); err != nil {
		return fmt.Errorf("nfc tsm %s: %v", job, err)
	}
	if job == tsm.JobRemove {
		if err := issuer(true); err != nil {
			return err
		}
	}
	c.Trace("nfc tsm %s: %s's counter as %X for %s", job, testhost.Kind, aid, app)
	return nil
}

// seRelay is the runner as the app relaying the TSM's commands: a channel
// of its session to each applet the TSM names, opened on first use.
type seRelay struct {
	c     *Core
	me    svc.NFCSEArgs
	chans map[string]string
}

func (s *seRelay) Transmit(aid, cmd []byte) ([]byte, error) {
	a := s.me
	k := strings.ToUpper(hex.EncodeToString(aid))
	if s.chans[k] == "" {
		a.AID = k
		var ch ui.SEChannel
		if err := s.c.nfcRPC(svc.NFCSEChannel, a, &ch); err != nil {
			return nil, err
		}
		s.chans[k] = ch.Channel
	}
	a.Channel, a.APDU = s.chans[k], hex.EncodeToString(cmd)
	var res ui.SETransmitRes
	if err := s.c.nfcRPC(svc.NFCSETransmit, a, &res); err != nil {
		return nil, err
	}
	return hex.DecodeString(res.APDU)
}

// nfcSEAPDU sends apdu through a channel of app's se.* session to the
// applet aid in eSE1, as the app does; want is its answer (hex), or
// closed: the channel fails with ui.ErrSEClosed.
func (r *Runner) nfcSEAPDU(app, aid, apdu, want string) error {
	c := r.C
	id := c.SEIdentity(app)
	if id == "" {
		return fmt.Errorf("nfc se-apdu: no app %s with a known developer key", app)
	}
	me := svc.NFCSEArgs{App: app, Identity: id, Reader: ui.SEReaderESE}
	var s ui.SESession
	if err := c.nfcRPC(svc.NFCSEOpen, me, &s); err != nil {
		return err
	}
	me.Session = s.Session
	defer c.nfcRPC(svc.NFCSEClose, me, nil)
	me.AID = aid
	var ch ui.SEChannel
	err := c.nfcRPC(svc.NFCSEChannel, me, &ch)
	var res ui.SETransmitRes
	if err == nil {
		me.Channel, me.APDU = ch.Channel, apdu
		err = c.nfcRPC(svc.NFCSETransmit, me, &res)
	}
	switch {
	case want == "closed" && err != nil && err.Error() == ui.ErrSEClosed:
	case want == "closed":
		return fmt.Errorf("%s through %s's channel to %s: %q (%v), not %q", apdu, app, aid, res.APDU, err, ui.ErrSEClosed)
	case err != nil:
		return fmt.Errorf("%s through %s's channel to %s: %v", apdu, app, aid, err)
	case !strings.EqualFold(res.APDU, want):
		return fmt.Errorf("%s through %s's channel to %s: %s, not %s", apdu, app, aid, res.APDU, want)
	}
	c.Trace("nfc se-apdu %s %s: %s", aid, apdu, cmp.Or(res.APDU, ui.ErrSEClosed))
	return nil
}
