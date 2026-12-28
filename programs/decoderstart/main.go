// phone-decoderstart starts one decoder (ffprobe, ffmpeg) for a service,
// as root starts it, whoever the service is (docs/17 §5):
// phone-decoders.socket (Accept=yes) has systemd start it as root, in a
// phone-decoders@ instance, for each connection, which is its fd 3.
//
//	phone-decoderstart [--group phone-decoders]
//
// It answers root and the group's processes alone (the socket's
// SocketGroup=): phone-decode, run in a decoder's place by phone-audiod
// and phone-mediad, which are in the group, or by the root Shell's own
// services. The decoder runs through phone-sandbox as the decoders' own
// user, without groups, in fresh namespaces (decoder.Serve), on the
// relay's descriptors.
package decoderstart

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/user"
	"strconv"

	"github.com/kario-os/kario/media/decoder"
	"github.com/kario-os/kario/wire"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	group := flag.String("group", "phone-decoders", "the group whose processes may ask for a decoder, besides root's (phone-decoders.socket's SocketGroup=)")
	flag.Parse()
	log.SetPrefix("phone-decoderstart: ")
	conn, err := connection()
	if err != nil {
		log.Fatal(err)
	}
	if err := serve(conn, *group); err != nil {
		log.Print(err)
	}
}

// connection is the connection systemd handed over: fd 3, the only one
// (LISTEN_FDS=1), for this process (LISTEN_PID).
func connection() (*os.File, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("no connection from systemd: phone-decoders.socket (Accept=yes) starts it with one, as fd 3")
	}
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	return os.NewFile(3, "connection"), nil
}

// serve answers conn if root or a process in group opened it, with the
// decoders as root runs them. The error says why there was no decoder.
func serve(conn *os.File, group string) error {
	peer, err := wire.PeerOfFile(conn)
	if err != nil {
		return err
	}
	gid, err := groupID(group)
	if err != nil {
		log.Printf("group %s: %v: root alone may ask", group, err)
	}
	if !allowed(peer, gid, err == nil) {
		return decoder.Refuse(conn, fmt.Errorf("refused %s: neither root nor in the group %s", peer, group))
	}
	if uid := os.Geteuid(); uid != 0 {
		return decoder.Refuse(conn, fmt.Errorf("runs as uid %d, not root: it could not give the decoder a user of its own", uid))
	}
	if err := decoder.Serve(decoder.Find(), conn); err != nil {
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
