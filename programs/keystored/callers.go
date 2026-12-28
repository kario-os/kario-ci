package keystored

import (
	"encoding/json"
	"fmt"
	"log"
	"os/user"
	"strconv"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

// callers is who may call what on keystored.sock (docs/17 §5.8), by the
// peer the kernel names for each connection: root and keystored's own
// user (on a developer machine the Shell, keystored and the services it
// starts all run as the developer) every method; the members of
// push.Group the attestation alone, as push.RegisterApp and without risk
// signals (phone-pushd proving the device to the push gateway: another
// app's attestation would let them speak as that app, and the signals are
// the Shell's word); anyone else nothing. Its socket lets in root and that
// group alone (phone-keystored.socket).
type callers struct {
	self  uint32 // keystored's own user
	pushd int    // push.Group's number; -1 where the system has none (a developer machine)
}

// callersOf is callers for a keystored running as user self.
func callersOf(self int) callers {
	c := callers{self: uint32(self), pushd: -1}
	if g, err := user.LookupGroup(push.Group); err == nil {
		if gid, err := strconv.Atoi(g.Gid); err == nil {
			c.pushd = gid
		}
	}
	return c
}

func (c callers) String() string {
	s := fmt.Sprintf("root and uid %d every method", c.self)
	if c.pushd < 0 {
		return s + "; no group " + push.Group + " here; anyone else nothing"
	}
	return fmt.Sprintf("%s; the group %s (%d) %s's attestation alone; anyone else nothing", s, push.Group, c.pushd, push.RegisterApp)
}

// may is whether peer may call method, for attest with app and with risk
// signals or without them: nil, or the refusal, which names the method.
func (c callers) may(peer *wire.Peer, method, app string, signals bool) error {
	switch {
	case peer == nil:
		return fmt.Errorf("%s: refused: phone-keystored could not read who is calling", method)
	case peer.UID == 0 || peer.UID == c.self:
		return nil
	case c.pushd >= 0 && peer.In(uint32(c.pushd)):
		if method == svc.KeyAttest && app == push.RegisterApp && !signals {
			return nil
		}
		return fmt.Errorf("%s: refused: the group %s may have %s attested, without risk signals, and nothing else", method, push.Group, push.RegisterApp)
	}
	return fmt.Errorf("%s: refused to uid %d", method, peer.UID)
}

// gate is may for wire.ServeGated: it reads attest's app as the handler
// does and logs each refusal, the request's contents left out (the method
// quoted and cut short: the caller wrote it).
func (c callers) gate(peer *wire.Peer, method string, params json.RawMessage) error {
	var p request
	_ = json.Unmarshal(params, &p) // what does not parse names no app; root's gets the handler's error, as before
	err := c.may(peer, method, p.App, p.Signals != nil)
	if err != nil {
		log.Printf("refused %.64q to %s", method, peer)
	}
	return err
}
