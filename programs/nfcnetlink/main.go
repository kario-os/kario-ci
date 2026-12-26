// phone-nfcnetlink is phone-nfcd's way to the kernel's NFC subsystem
// (nfc = "netlink", the OnePlus 6T), whose commands that change the
// device ask CAP_NET_ADMIN of the task that sends them (docs/17 §5.8):
// phone-nfcnetlink.socket (Accept=yes) has systemd start it for each
// connection, which is its fd 3, in a phone-nfcnetlink@ instance, as a
// user of its own with that capability alone, in the initial network
// namespace, where alone the subsystem is.
//
//	phone-nfcnetlink [--user phone-nfcd]
//
// It answers root and the user's processes alone: it opens the
// subsystem's two generic netlink sockets, then opens no netlink socket
// of another protocol (sandbox.GenericNetlinkOnly), and relays the nfc
// family's commands nfcd sends, each checked, the family's events and
// the targets' raw sockets (nfc.NetlinkRelay).
package nfcnetlink

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"strconv"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/wire"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	client := flag.String("user", "phone-nfcd", "the user whose processes may use it, besides root's")
	flag.Parse()
	log.SetPrefix("phone-nfcnetlink: ")
	conn, err := connection()
	if err != nil {
		log.Fatal(err)
	}
	if err := serve(conn, *client); err != nil {
		log.Fatal(err)
	}
}

// connection is the connection systemd handed over: fd 3, the only one
// (LISTEN_FDS=1), for this process (LISTEN_PID).
func connection() (*os.File, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("no connection from systemd: phone-nfcnetlink.socket (Accept=yes) starts it with one, as fd 3")
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	return os.NewFile(3, "connection"), nil
}

// serve relays for conn if root or client's user opened it, until the
// peer hangs up. The error says why it stopped otherwise.
func serve(conn *os.File, client string) error {
	defer conn.Close()
	peer, err := wire.PeerOfFile(conn)
	if err != nil {
		return err
	}
	uid, err := userID(client)
	if err != nil {
		log.Printf("user %s: %v: root alone may use it", client, err)
	}
	if !allowed(peer, uid, err == nil) {
		return fmt.Errorf("refused %s: neither root nor %s", peer, client)
	}
	r, err := nfc.DialNetlinkRelay()
	if err != nil {
		return err
	}
	defer r.Close()
	if err := confine(); err != nil {
		return err
	}
	if err := r.Serve(conn); err != nil {
		return fmt.Errorf("%s: %w", peer, err)
	}
	return nil
}

func userID(name string) (uint32, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseUint(u.Uid, 10, 32)
	return uint32(id), err
}

// allowed: root, or the client's user (uid, when known).
func allowed(p *wire.Peer, uid uint32, known bool) bool {
	return p.UID == 0 || known && p.UID == uid
}

// confine: once the subsystem's sockets are open, no netlink socket of
// another protocol, which CAP_NET_ADMIN would let change the routes, the
// addresses or the firewall, and no request that changes an interface;
// systemd narrows sockets by family alone.
func confine() error {
	if err := sandbox.GenericNetlinkOnly(); err != nil {
		return fmt.Errorf("generic netlink only: %w", err)
	}
	log.Print("no netlink socket but generic netlink from here on")
	return nil
}
