// phone-applet-testhost is the applet host QEMU's images run for the
// selftest (30-nfc.md §6.3.1, hal/se/testhost): the counter purse, an
// applet kind phone-nfcd has no code for, run for nfcd's simulated eSE1
// on the socket its socket unit makes in the run directory, which only
// phone-nfcd may connect to. It keeps nothing: each command comes with
// the applet's state and its answer takes it back. No phone's image has
// it (tools/productcheck.py refuses its package).
//
//	phone-applet-testhost [--run-dir /run/phone] [--caller phone-nfcd]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/testhost"
	"github.com/kario-os/kario/wire"
)

func main() {
	runDir := flag.String("run-dir", "/run/phone", "the directory of its socket ("+testhost.Socket+")")
	caller := flag.String("caller", "phone-nfcd", "the user whose element it answers (root and its own user too)")
	flag.Parse()
	log.SetFlags(0)
	log.Fatal(serve(*runDir, *caller))
}

func serve(runDir, caller string) error {
	u, err := user.Lookup(caller)
	if err != nil {
		return err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return err
	}
	return wire.ServeGated(filepath.Join(runDir, testhost.Socket), callers(uint32(uid)), se.ServeApplets(testhost.Kinds))
}

// callers lets root, its own user and the element's (uid) call; whoever
// else connects, a peer it cannot read too, is refused.
func callers(uid uint32) wire.Gate {
	self := uint32(os.Getuid())
	return func(p *wire.Peer, method string, _ json.RawMessage) error {
		if p != nil && (p.UID == 0 || p.UID == self || p.UID == uid) {
			return nil
		}
		return fmt.Errorf("%s: only the secure element's service calls the applet host", method)
	}
}
