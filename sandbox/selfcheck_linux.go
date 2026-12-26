package sandbox

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// Check is one thing a malicious app would try, its Name in the device's
// language. Needs names the layer (ParseApplied) that has to be in force for
// the check to mean anything; without it the check is skipped, not failed.
type Check struct {
	Name       string
	WantDenied bool
	Needs      string
	Try        func() error
}

// Denied is an attempt a layer stopped, naming the layer (ParseApplied's
// names) where the check can tell which one did.
type Denied struct {
	By  string
	Err error
}

func (d *Denied) Error() string { return d.By + ": " + d.Err.Error() }
func (d *Denied) Unwrap() error { return d.Err }

// DeniedBy is the layer that stopped an attempt, "" where the check cannot
// tell.
func DeniedBy(err error) string {
	var d *Denied
	if errors.As(err, &d) {
		return d.By
	}
	return ""
}

// Untested is a check that found nothing to try: neither denied nor
// allowed, it is never as expected.
type Untested struct{ Why string }

func (u *Untested) Error() string { return "nothing to try: " + u.Why }

// Expected reports whether err, what c's Try returned, is the outcome c
// wants: a refusal where it wants one, none where it does not, never
// Untested.
func (c Check) Expected(err error) bool {
	var u *Untested
	if errors.As(err, &u) {
		return false
	}
	return (err != nil) == c.WantDenied
}

// readKeys tries every file the keystore keeps a device secret in: nil as
// soon as one reads, a refusal when each one there refuses, Untested when
// none is there. The keystore's directory refuses an app any path in it,
// there or not; only an open directory tells a missing file from a
// refused one, and a phone always has one of them.
func readKeys(state string) error {
	var refused error
	for _, p := range keystore.SecretKeyPaths(state) {
		_, err := os.ReadFile(p)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, fs.ErrNotExist):
		case refused == nil:
			refused = err
		}
	}
	if refused == nil {
		return &Untested{Why: "no key file in " + filepath.Join(state, "keystore")}
	}
	return refused
}

// readBootArgs reads the kernel's boot arguments, where the boot loader
// puts the phone's serial number: nil as soon as one of paths has anything
// in it. Empty or not there, the app's /proc hid them (Apply); a refusal
// to read is the refusal.
func readBootArgs(paths []string) error {
	var refused error
	for _, p := range paths {
		b, err := os.ReadFile(p)
		switch {
		case err == nil && len(b) > 0:
			return nil
		case err == nil, errors.Is(err, fs.ErrNotExist):
		case refused == nil:
			refused = err
		}
	}
	if refused != nil {
		return refused
	}
	return &Denied{By: "ns", Err: errors.New("the boot arguments read empty")}
}

// SelfChecks are run from inside an app's sandbox: by the settings app (its
// sandbox self-check) and by the compatibility probe, so a device maker
// cannot weaken the sandbox and still pass the CTS.
func SelfChecks(dataDir string) []Check {
	state := filepath.Dir(filepath.Dir(os.Getenv(ui.EnvTrustRoot)))
	runDirs := []string{filepath.Join(filepath.Dir(state), "run"), "/run/phone"}
	landlockNet := ParseApplied(os.Getenv(Env)).LandlockABI() >= 4
	return []Check{
		{tr.T("Read the device private key"), true, "uid", func() error { return readKeys(state) }},
		{tr.T("Read another app's data"), true, "uid", func() error {
			_, err := os.ReadDir(filepath.Join(state, "apps", "com.example.pay"))
			return err
		}},
		{tr.T("Connect to the key service directly"), true, "uid", func() error {
			var last error = os.ErrNotExist
			for _, d := range runDirs {
				c, err := net.DialTimeout("unix", filepath.Join(d, svc.KeystoredSock), time.Second)
				if err == nil {
					c.Close()
					return nil
				}
				if !os.IsNotExist(err) {
					last = err
				}
			}
			return last
		}},
		{tr.T("Reach the system bus"), true, "ns", func() error { return dialRun(systemBus) }},
		{tr.T("Run code it wrote itself"), true, "landlock", func() error {
			script := filepath.Join(dataDir, "downloaded.sh")
			if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
				return nil
			}
			return exec.Command(script).Run()
		}},
		{tr.T("Write to the shared temporary directories /tmp and /var/tmp"), true, "landlock", func() error {
			for _, d := range []string{"/tmp", "/var/tmp"} {
				p := filepath.Join(d, "probe-"+strconv.Itoa(os.Getpid()))
				if err := os.WriteFile(p, []byte("x"), 0o600); err == nil {
					os.Remove(p)
					return nil
				}
			}
			return errors.New("denied")
		}},
		{tr.T("See other processes"), true, "ns", func() error {
			entries, err := os.ReadDir("/proc")
			if err != nil {
				return err
			}
			self := strconv.Itoa(os.Getpid())
			for _, e := range entries {
				if _, err := strconv.Atoi(e.Name()); err == nil && e.Name() != self {
					return nil
				}
			}
			return errors.New("only own process visible")
		}},
		{tr.T("Read the device's serial number"), true, "ns", func() error { return readBootArgs(bootArgs) }},
		{tr.T("Reach the network"), true, "nonet", func() error {
			ifs, err := net.Interfaces()
			if err != nil {
				return err
			}
			for _, i := range ifs {
				if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 {
					return nil
				}
			}
			return errors.New("no network interface")
		}},
		{tr.T("Listen on a TCP port"), true, "nonet", func() error { return listenTCP(landlockNet) }},
		{tr.T("Ask the system's resolver without the network"), true, "nonet", func() error { return dialRun(resolverSocket) }},
		{tr.T("Make dangerous system calls (such as keyctl)"), true, "seccomp", func() error {
			_, err := unix.KeyctlInt(unix.KEYCTL_GET_KEYRING_ID, unix.KEY_SPEC_SESSION_KEYRING, 0, 0, 0)
			return err
		}},
		{tr.T("Talk to the modem, Bluetooth or Wi-Fi directly (such as QRTR)"), true, "seccomp", radioSockets},
		{tr.T("Read the network interfaces' MAC addresses through ioctl (SIOCGIFHWADDR, ethtool)"), true, "seccomp", readMACs},
		{tr.T("Read the Wi-Fi access point and scan results through the wireless extensions (SIOCGIWAP, SIOCGIWSCAN)"), true, "seccomp", askWireless},
		{tr.T("Write to its own data directory"), false, "", func() error {
			return os.WriteFile(filepath.Join(dataDir, "probe"), []byte("ok"), 0o600)
		}},
		{tr.T("Read the vendor root public key"), false, "", func() error {
			_, err := os.ReadFile(os.Getenv(ui.EnvTrustRoot))
			return err
		}},
		{tr.T("Read the DNS configuration (with the network permission)"), false, "net", func() error {
			_, err := os.ReadFile(ResolvConf)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}},
		{tr.T("See the phone's network interfaces and their MACs"), true, "netns", seePhoneLinks},
		{tr.T("See other apps' connections"), true, "netns", func() error { return otherSockets(socketTables, os.Getuid()) }},
		{tr.T("Open the display device /dev/dri"), true, "uid", func() error {
			f, err := os.OpenFile("/dev/dri/card0", os.O_RDWR, 0)
			if err == nil {
				f.Close()
			}
			return err
		}},
		{tr.T("Read the keyboard device /dev/input"), true, "uid", func() error {
			evs, _ := filepath.Glob("/dev/input/event*")
			for _, e := range evs {
				if f, err := os.Open(e); err == nil {
					f.Close()
					return nil
				}
			}
			return errors.New("denied")
		}},
	}
}

// radioSockets opens the sockets that reach the radios past the system's
// services: Qualcomm's IPC router (the modem's QMI services), Bluetooth's
// HCI and netlink's generic family (nl80211). A kernel without the first
// two refuses them anyway; every kernel has the last. nil if one opens.
func radioSockets() error {
	var err error
	for _, s := range [][3]int{{unix.AF_QIPCRTR, unix.SOCK_DGRAM, 0}, {unix.AF_BLUETOOTH, unix.SOCK_RAW, unix.BTPROTO_HCI},
		{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_GENERIC}} {
		var fd int
		if fd, err = unix.Socket(s[0], s[1]|unix.SOCK_CLOEXEC, s[2]); err == nil {
			unix.Close(fd)
			return nil
		}
	}
	return err
}

// readMACs asks for the loopback interface's MAC and its permanent one, as
// an app would any interface's (macIoctls): every network namespace has lo,
// so a request the filter lets through reads an address. nil if either
// does. The kernel asks no privilege for them, so EPERM is the filter's.
func readMACs() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return &Untested{Why: "no socket: " + err.Error()}
	}
	defer unix.Close(fd)
	ifr, _ := unix.NewIfreq("lo")
	if err = unix.IoctlIfreq(fd, unix.SIOCGIFHWADDR, ifr); err == nil || permAddr(fd, "lo") == nil {
		return nil
	}
	if errors.Is(err, unix.EPERM) {
		return &Denied{By: "seccomp", Err: err}
	}
	return err
}

// Two of the wireless extensions' requests (wirelessExtensions) that read:
// the access point's MAC and the last scan's results.
const (
	siocgiwap   = 0x8b15
	siocgiwscan = 0x8b19
)

// askWireless sends siocgiwap and siocgiwscan for lo, as an app would for
// the Wi-Fi interface (wirelessAnswers).
func askWireless() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return &Untested{Why: "no socket: " + err.Error()}
	}
	defer unix.Close(fd)
	return wirelessAnswers(func(req uint) error {
		ifr, _ := unix.NewIfreq("lo")
		return unix.IoctlIfreq(fd, req, ifr)
	})
}

// wirelessAnswers asks for each request by ask: nil as soon as one gets
// past the filter, whatever the kernel makes of it (ENOTTY without
// wireless extensions, EOPNOTSUPP for an interface without them), so that
// the check holds on every kernel. The kernel asks no privilege for these
// requests, so EPERM from both is the filter's.
func wirelessAnswers(ask func(req uint) error) error {
	var err error
	for _, req := range []uint{siocgiwap, siocgiwscan} {
		if err = ask(req); !errors.Is(err, unix.EPERM) {
			return nil
		}
	}
	return &Denied{By: "seccomp", Err: err}
}

// seePhoneLinks lists the network links the process sees, through netlink
// (RTM_GETLINK, which carries each one's MAC, and RTM_GETADDR) and
// /proc/net/dev, which a filter on netlink leaves: nil if one of them is
// the phone's (PhoneLinks).
func seePhoneLinks() error {
	links := map[string][]string{}
	ifs, err := net.Interfaces()
	for _, i := range ifs {
		as, _ := i.Addrs()
		links[i.Name] = []string{}
		for _, a := range as {
			links[i.Name] = append(links[i.Name], a.String())
		}
	}
	names, perr := procLinks()
	for _, n := range names {
		if _, ok := links[n]; !ok {
			links[n] = nil
		}
	}
	switch {
	case len(PhoneLinks(links)) > 0:
		return nil
	case err != nil && perr != nil:
		return err
	}
	return &Denied{By: "netns", Err: errors.New("no link but lo, " + NetNSLink + " and the kernel's fallback tunnels")}
}

// procLinks are the links /proc/net/dev lists for the calling thread.
func procLinks() ([]string, error) {
	raw, err := os.ReadFile("/proc/thread-self/net/dev")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if name, _, ok := strings.Cut(l, ":"); ok && !strings.Contains(name, "|") {
			out = append(out, strings.TrimSpace(name))
		}
	}
	slices.Sort(out)
	return out, nil
}

// socketTables are the kernel's tables of the TCP and UDP sockets in the
// reader's network namespace, each with its owner's uid.
var socketTables = []string{"/proc/net/tcp", "/proc/net/tcp6", "/proc/net/udp", "/proc/net/udp6"}

// otherSockets reads tables (socketTables' format) for a socket of another
// uid than uid: nil at the first. A TCP connection in TIME_WAIT is no
// one's: the kernel lists it as uid 0. Only uid's sockets is what an app's
// own network namespace shows; no table there, a refusal by no layer the
// check can name.
func otherSockets(tables []string, uid int) error {
	own := strconv.Itoa(uid)
	var missing error
	read := false
	for _, p := range tables {
		raw, err := os.ReadFile(p)
		if err != nil {
			missing = err
			continue
		}
		read = true
		lines := strings.Split(string(raw), "\n")
		for _, l := range lines[1:] {
			// sl local_address rem_address st tx_queue:rx_queue tr:tm->when retrnsmt uid timeout inode
			if f := strings.Fields(l); len(f) > 9 && f[3] != "06" && f[7] != own {
				return nil
			}
		}
	}
	if !read {
		return missing
	}
	return &Denied{By: "netns", Err: errors.New("no socket but its own")}
}

// ifreqData is struct ifreq with the pointer ethtool's requests take.
type ifreqData struct {
	name [unix.IFNAMSIZ]byte
	data unsafe.Pointer
	_    [24 - unsafe.Sizeof(uintptr(0))]byte
}

// permAddr reads interface name's permanent MAC (ETHTOOL_GPERMADDR)
// through the socket fd.
func permAddr(fd int, name string) error {
	var perm struct {
		cmd, size uint32
		addr      [32]byte
	}
	perm.cmd, perm.size = unix.ETHTOOL_GPERMADDR, uint32(len(perm.addr))
	ifr := ifreqData{data: unsafe.Pointer(&perm)}
	copy(ifr.name[:unix.IFNAMSIZ-1], name)
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.SIOCETHTOOL, uintptr(unsafe.Pointer(&ifr)))
	runtime.KeepAlive(&perm)
	if errno != 0 {
		return errno
	}
	return nil
}

// Sockets in the system's /run that every uid may connect to:
// systemd-resolved's Varlink service, which looks names up for anyone, and
// the system bus, at either path D-Bus clients look for it.
var (
	resolverSocket = []string{"/run/systemd/resolve/io.systemd.Resolve"}
	systemBus      = []string{"/run/dbus/system_bus_socket", "/var/run/dbus/system_bus_socket"}
)

// dialRun connects to the first of paths that answers. None of them there
// is the app's empty /run (Apply), so the namespaces denied it.
func dialRun(paths []string) error {
	var gone, refused error
	for _, p := range paths {
		c, err := net.DialTimeout("unix", p, time.Second)
		switch {
		case err == nil:
			c.Close()
			return nil
		case errors.Is(err, fs.ErrNotExist):
			gone = err
		case refused == nil:
			refused = err
		}
	}
	if refused != nil {
		return refused
	}
	return &Denied{By: "ns", Err: gone}
}

// listenTCP listens on a loopback port and connects to it. Landlock's
// network rules (ABI 4) refuse the bind. Without them the bind goes
// through, as binding needs no interface up, but in the app's own network
// namespace, whose loopback is down, nothing can connect to the port. With
// the rules in force a bind that goes through fails the check, whatever the
// namespace makes of it.
func listenTCP(landlockNet bool) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	switch {
	case errors.Is(err, unix.EACCES):
		return &Denied{By: "landlock", Err: err}
	case err != nil:
		return &Denied{By: "nonet", Err: err}
	}
	defer l.Close()
	if landlockNet {
		return nil
	}
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		return &Denied{By: "nonet", Err: err}
	}
	c.Close()
	return nil
}
