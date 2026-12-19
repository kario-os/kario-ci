// phone-camerastart runs the camera's helper for a phone-mediad that runs
// as a user of its own (docs/17 §5.8): phone-camerad.socket (Accept=yes)
// has systemd start it as root, in a phone-camerad@ instance, for each
// connection, which is its fd 3.
//
//	phone-camerastart [--group phone-mediad] [--helper path]
//
// It answers root and the group's processes alone (the socket's
// SocketGroup=), as camerad.Serve does: the helper through phone-sandbox
// with its own uid, the video group and fresh namespaces, as a mediad
// running as root starts it, the connection its socket.
package camerastart

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"strconv"

	"github.com/kario-os/kario/camerad"
	"github.com/kario-os/kario/wire"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	group := flag.String("group", "phone-mediad", "the group whose processes may ask for the camera, besides root's (phone-camerad.socket's SocketGroup=)")
	helper := flag.String("helper", "", "the camera's helper (default: phone-camerad in the install prefix's lib/phone/bin)")
	flag.Parse()
	log.SetPrefix("phone-camerastart: ")
	conn, err := connection()
	if err != nil {
		log.Fatal(err)
	}
	if err := serve(conn, *group, *helper); err != nil {
		log.Print(err)
	}
}

// connection is the connection systemd handed over: fd 3, the only one
// (LISTEN_FDS=1), for this process (LISTEN_PID).
func connection() (*os.File, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("no connection from systemd: phone-camerad.socket (Accept=yes) starts it with one, as fd 3")
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	return os.NewFile(3, "connection"), nil
}

// serve answers conn if root or a process in group opened it, with the
// helper at helper ("": the installed one). The error says why there was
// no helper, or how it ended.
func serve(conn *os.File, group, helper string) error {
	peer, err := wire.PeerOfFile(conn)
	if err != nil {
		return err
	}
	gid, err := groupID(group)
	if err != nil {
		log.Printf("group %s: %v: root alone may ask", group, err)
	}
	if !allowed(peer, gid, err == nil) {
		return camerad.Refuse(conn, fmt.Errorf("refused %s: neither root nor in the group %s", peer, group))
	}
	c, err := camerad.Installed(helper)
	if err == nil {
		err = camerad.Serve(c, conn)
	} else {
		err = camerad.Refuse(conn, err)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", peer, err)
	}
	return nil
}

func groupID(name string) (uint32, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseUint(g.Gid, 10, 32)
	return uint32(id), err
}

// allowed: root, or a process in the group (gid, when known).
func allowed(p *wire.Peer, gid uint32, known bool) bool {
	return p.UID == 0 || known && p.In(gid)
}
