package nfcd

import (
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// The SIM as a secure element (30-nfc.md §6.2): the reader SIM1 is the
// card in the modem, whose logical channels phone-telephonyd opens and
// carries APDUs on; telephonyd owns the modem (through ModemManager on a
// phone), nfcd never reaches it itself. nfcd is SIM1's access control
// enforcer as it is eSE1's, from the card's own rules (hal/se's UICC reads
// its ARA-M, else its ARF, whose application telephonyd's reading of
// EF_DIR may name). It hears telephonyd's events only while an app has a session
// to the SIM, so the modem's news never wakes it otherwise: the card taken
// out (svc.TelEventUICC), or telephonyd gone with the channels it kept,
// closes every session.

// SIM1 is the SIM's reader, as Open Mobile API names it.
const SIM1 = "SIM1"

// uiccTimeout: what a channel's open, APDU or close may take. Through a
// QMI modem each is a request and an answer; an applet computing a
// signature takes a few hundred milliseconds of that.
const uiccTimeout = 10 * time.Second

// telCard is se.Card over telephonyd's socket.
type telCard struct {
	sock string
	mu   sync.Mutex
	cl   *wire.Client
}

func (t *telCard) client() (*wire.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cl != nil && !t.cl.Lost() {
		return t.cl, nil
	}
	cl, err := wire.Dial(t.sock)
	if err != nil {
		return nil, se.ErrAbsent
	}
	t.cl = cl
	return cl, nil
}

func (t *telCard) call(method string, a svc.TelUICCArgs, out any) error {
	cl, err := t.client()
	if err != nil {
		return err
	}
	err = cl.CallTimeout(method, a, out, uiccTimeout)
	// A request that could not be written went to a telephonyd that is
	// gone, before the connection's reader heard of it (Lost).
	var unsent *net.OpError
	switch {
	case err == nil:
		return nil
	case cl.Lost(), errors.As(err, &unsent):
		return se.ErrAbsent
	}
	switch err.Error() {
	case svc.TelErrUICCNoApplet:
		return se.ErrNoApplet
	case svc.TelErrUICCNoChannel:
		return se.ErrNoChannel
	case svc.TelErrUICCClosed:
		return se.ErrClosed
	case svc.TelErrNoSIM, svc.TelErrUICCUnavailable:
		return se.ErrAbsent
	case svc.TelErrUICCNoDir:
		return se.ErrNoFile
	}
	return err
}

// state: whether the card is in; an error when telephonyd is not there or
// its backend has no channels.
func (t *telCard) state() (bool, error) {
	var st svc.TelUICCCard
	if err := t.call(svc.TelUICCState, svc.TelUICCArgs{}, &st); err != nil {
		return false, err
	}
	return st.Card, nil
}

// OpenChannel with no aid asks for a channel to no applet: uicc.open
// without one.
func (t *telCard) OpenChannel(aid []byte) (string, []byte, error) {
	var r svc.TelUICCOpened
	if err := t.call(svc.TelUICCOpen, svc.TelUICCArgs{AID: strings.ToUpper(hex.EncodeToString(aid))}, &r); err != nil {
		return "", nil, err
	}
	sel, err := hex.DecodeString(r.Select)
	if err != nil {
		return "", nil, errors.New("telephonyd's answer to a SELECT is not hex")
	}
	return r.Channel, sel, nil
}

func (t *telCard) Transmit(ch string, cmd []byte) ([]byte, error) {
	var r struct {
		APDU string `json:"apdu"`
	}
	if err := t.call(svc.TelUICCTransmit, svc.TelUICCArgs{Channel: ch, APDU: strings.ToUpper(hex.EncodeToString(cmd))}, &r); err != nil {
		if errors.Is(err, se.ErrAbsent) {
			return nil, se.ErrClosed
		}
		return nil, err
	}
	out, err := hex.DecodeString(r.APDU)
	if err != nil {
		return nil, errors.New("telephonyd's answer to an APDU is not hex")
	}
	return out, nil
}

func (t *telCard) CloseChannel(ch string) {
	_ = t.call(svc.TelUICCClose, svc.TelUICCArgs{Channel: ch}, nil)
}

// ReadDir is the card's EF_DIR as the modem reads it (se.DirReader).
func (t *telCard) ReadDir() ([][]byte, error) {
	var r svc.TelUICCRecords
	if err := t.call(svc.TelUICCDir, svc.TelUICCArgs{}, &r); err != nil {
		return nil, err
	}
	records := make([][]byte, len(r.Records))
	for i, h := range r.Records {
		b, err := hex.DecodeString(h)
		if err != nil {
			return nil, errors.New("telephonyd's EF_DIR is not hex")
		}
		records[i] = b
	}
	return records, nil
}

// simReader is SIM1: the card, its sessions' enforcer, and the watch on
// telephonyd's events while a session is open.
type simReader struct {
	card *telCard
	u    *se.UICC
	// watch: the connection subscribed to telephonyd's events, nil while
	// no session is open; gen tells a watch that ended from the current one.
	watch net.Conn
	gen   int
}

func newSIMReader(sock string) *simReader {
	card := &telCard{sock: sock}
	return &simReader{card: card, u: se.NewUICC(SIM1, card)}
}

// startWatch subscribes to telephonyd's events, once it has answered the
// subscription; gone runs (on the watch's goroutine) when the card left
// or telephonyd went.
func (r *simReader) startWatch(gone func(gen int)) error {
	nc, err := net.Dial("unix", r.card.sock)
	if err != nil {
		return se.ErrAbsent
	}
	conn := wire.New(nc)
	if err := conn.Send(wire.RPC{ID: 1, Method: wire.Subscribe}); err != nil {
		nc.Close()
		return se.ErrAbsent
	}
	for {
		var ev wire.RPC
		_ = nc.SetReadDeadline(time.Now().Add(uiccTimeout))
		if err := conn.Recv(&ev); err != nil {
			nc.Close()
			return se.ErrAbsent
		}
		if ev.ID == 1 {
			break
		}
	}
	_ = nc.SetReadDeadline(time.Time{})
	r.gen++
	r.watch = nc
	go func(gen int) {
		for {
			var ev struct {
				Event string `json:"event"`
			}
			if err := conn.Recv(&ev); err != nil || ev.Event == svc.TelEventUICC {
				nc.Close()
				gone(gen)
				return
			}
		}
	}(r.gen)
	return nil
}

func (r *simReader) stopWatch() {
	if r.watch != nil {
		r.watch.Close()
		r.watch = nil
		r.gen++
	}
}
