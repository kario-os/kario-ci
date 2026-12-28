package shell

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/rtc"
	"github.com/kario-os/kario/rtnl"
)

// The first boot case's device steps (headless.go), on the emulator: a
// freshly flashed phone with the USB cable out (docs/28 §6.1). The
// bring-up images' USB console link is a veth named as theirs (dbg0),
// configured by their networkd file (phone-bringup-network, in the
// emulator's image too), its other end left down in a namespace of its
// own: a link without carrier. The emulator's own link (eth0, QEMU's
// ip=dhcp) leaves networkd and goes down, as a phone has none. The clock
// goes back, and timesyncd starts as after a flash (no clock file kept)
// with the selftest's NTP server for its server: on the test access
// point's address, answering with the true time (the time at
// first-clock on, kept on the monotonic clock). first-clock off puts it
// all back, and so does the end of a case that left it on (finish).

const (
	consoleLink, consolePeer = "dbg0", "dbg0p"
	consoleNetFile           = "/etc/systemd/network/10-phone-bringup.network"
	firstClockEth            = "eth0"
	firstClockEthFile        = "/run/systemd/network/00-kario-selftest-eth0.network"
	firstClockConf           = "/run/systemd/timesyncd.conf.d/50-kario-selftest.conf"
	timesyncClock            = "/var/lib/systemd/timesync/clock"
	firstClockSlack          = 2 * time.Second
)

// firstClock is the case's emulation while it is on.
type firstClock struct {
	truth time.Time // with its monotonic reading
	ntp   *net.UDPConn
	ns    *os.File
	eth   bool
}

var firstClockOn *firstClock

// now is the true time, without a monotonic reading.
func (f *firstClock) now() time.Time { return f.truth.Round(0).Add(time.Since(f.truth)) }

// firstClockOff says why the first boot case cannot run here, "" when it can.
func (c *Core) firstClockOff() string {
	switch {
	case c.locale.timeSync == "":
		return "the Shell does not drive systemd-timesyncd here"
	case !c.canCellNet():
		return "no systemd-networkd the Shell configures"
	}
	if _, err := os.Stat(consoleNetFile); err != nil {
		return "the image has no USB console link file (phone-bringup-network): " + err.Error()
	}
	return ""
}

func (r *Runner) firstClockStep(arg string) error {
	f := strings.Fields(arg)
	switch {
	case len(f) == 2 && f[0] == "on":
		days, err := strconv.Atoi(f[1])
		if err != nil || days < 1 {
			return errors.New("usage: first-clock on <days back>")
		}
		if firstClockOn != nil {
			return errors.New("first-clock is on already")
		}
		fc := &firstClock{truth: time.Now()}
		firstClockOn = fc
		if err := fc.start(time.Duration(days) * 24 * time.Hour); err != nil {
			fc.stop()
			firstClockOn = nil
			return err
		}
		r.C.log.Printf("selftest: first boot: the clock %d days back, %s without carrier, timesyncd's server %s", days,
			consoleLink, testAPAddr())
	case len(f) >= 1 && f[0] == "synced":
		ms := 30000
		if len(f) == 2 {
			ms, _ = strconv.Atoi(f[1])
		}
		fc := firstClockOn
		if fc == nil {
			return errors.New("first-clock is not on")
		}
		var off time.Duration
		if _, ok := r.waitFor(func(string) bool {
			off = time.Now().Round(0).Sub(fc.now())
			return ntpSynced() && off > -firstClockSlack && off < firstClockSlack
		}, ms); !ok {
			return fmt.Errorf("the clock is %s off the true time, timesyncd synchronised %v; networkd: %s", off.Round(time.Second),
				ntpSynced(), networkdState())
		}
	case len(f) == 1 && f[0] == "off":
		if fc := firstClockOn; fc != nil {
			firstClockOn = nil
			return fc.stop()
		}
	default:
		return errors.New("usage: first-clock on <days back> | synced [ms] | off")
	}
	return nil
}

// firstClockEnd puts back what a case left on.
func (r *Runner) firstClockEnd() {
	if fc := firstClockOn; fc != nil {
		firstClockOn = nil
		err := fc.stop()
		fmt.Fprintf(r.Out, "  first-clock: put back at the end of the case: %v\n", err)
	}
}

func testAPAddr() string { return strings.Split(testAPNet, "/")[0] }

func (fc *firstClock) start(back time.Duration) error {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 123})
	if err != nil {
		return fmt.Errorf("the NTP server: %w", err)
	}
	fc.ntp = conn
	go fc.serve(conn)
	if err := os.MkdirAll(filepath.Dir(firstClockConf), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(firstClockConf, []byte("[Time]\nNTP="+testAPAddr()+"\n"), 0o644); err != nil {
		return err
	}
	if err := unitDo("stop", "systemd-timesyncd.service"); err != nil {
		return err
	}
	if err := os.Remove(timesyncClock); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := rtc.SetSystem(fc.now().Add(-back)); err != nil {
		return fmt.Errorf("setting the clock: %w", err)
	}
	ns, err := rtnl.Netns()
	if err != nil {
		return err
	}
	fc.ns = ns
	_ = rtnl.DeleteLink(consoleLink, nil)
	if err := rtnl.Veth(consoleLink, consolePeer, ns); err != nil {
		return fmt.Errorf("veth: %w", err)
	}
	if _, err := net.InterfaceByName(firstClockEth); err == nil {
		fc.eth = true
		if err := os.WriteFile(firstClockEthFile, []byte(unmanagedConf("Name", firstClockEth)), 0o644); err != nil {
			return err
		}
		if out, err := exec.Command("networkctl", "reload").CombinedOutput(); err != nil {
			return fmt.Errorf("networkctl reload: %v: %s", err, out)
		}
		for _, args := range [][]string{{"addr", "flush", "dev", firstClockEth}, {"link", "set", firstClockEth, "down"}} {
			if out, err := exec.Command("ip", args...).CombinedOutput(); err != nil {
				return fmt.Errorf("ip %s: %v: %s", strings.Join(args, " "), err, out)
			}
		}
	}
	return unitDo("start", "systemd-timesyncd.service")
}

// stop puts back what start changed, as far as it got.
func (fc *firstClock) stop() error {
	var errs []error
	if fc.ntp != nil {
		fc.ntp.Close()
	}
	if err := os.Remove(firstClockConf); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if fc.ns != nil {
		if err := rtnl.DeleteLink(consoleLink, nil); err != nil {
			errs = append(errs, err)
		}
		fc.ns.Close()
	}
	if fc.eth {
		if err := os.Remove(firstClockEthFile); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
		if out, err := exec.Command("networkctl", "reload").CombinedOutput(); err != nil {
			errs = append(errs, fmt.Errorf("networkctl reload: %v: %s", err, out))
		}
		if out, err := exec.Command("ip", "link", "set", firstClockEth, "up").CombinedOutput(); err != nil {
			errs = append(errs, fmt.Errorf("ip link set %s up: %v: %s", firstClockEth, err, out))
		}
	}
	if d := time.Now().Round(0).Sub(fc.now()); d < -firstClockSlack || d > firstClockSlack {
		if err := rtc.SetSystem(fc.now()); err != nil {
			errs = append(errs, fmt.Errorf("setting the clock back: %w", err))
		}
	}
	if err := unitDo("restart", "systemd-timesyncd.service"); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// serve answers NTP requests (RFC 5905's server mode) with the true time.
func (fc *firstClock) serve(conn *net.UDPConn) {
	buf := make([]byte, 512)
	for {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 48 {
			continue
		}
		recv := ntpStamp(fc.now())
		out := make([]byte, 48)
		out[0] = buf[0]&0x38 | 4 // the client's version, server mode, no leap warning
		out[1] = 1               // stratum: a reference clock
		out[2] = buf[2]
		out[3] = 0xec                                            // precision 2^-20 s
		binary.BigEndian.PutUint32(out[8:], 0x10)                // root dispersion
		copy(out[12:16], "KARI")                                 // reference
		binary.BigEndian.PutUint64(out[16:], recv)               // reference time
		copy(out[24:32], buf[40:48])                             // origin: the client's transmit time
		binary.BigEndian.PutUint64(out[32:], recv)               // receive time
		binary.BigEndian.PutUint64(out[40:], ntpStamp(fc.now())) // transmit time
		_, _ = conn.WriteToUDP(out, from)
	}
}

// ntpStamp is t in NTP's format: seconds since 1900 and a binary fraction.
func ntpStamp(t time.Time) uint64 {
	const from1900 = 2208988800
	return uint64(t.Unix()+from1900)<<32 | uint64(t.Nanosecond())<<32/1e9
}

// unitDo runs systemctl's verb on a unit.
func unitDo(verb, unit string) error {
	if _, said, err := systemctl(verb, unit); err != nil {
		return fmt.Errorf("systemctl %s %s: %v: %s", verb, unit, err, said)
	}
	return nil
}

// networkdState is networkd's summary for the whole system and for the
// console link (its private state files, for the failure's message).
func networkdState() string {
	var out []string
	if raw, err := os.ReadFile("/run/systemd/netif/state"); err == nil {
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, "ONLINE_STATE=") || strings.HasPrefix(l, "CARRIER_STATE=") || strings.HasPrefix(l, "ADDRESS_STATE=") {
				out = append(out, l)
			}
		}
		if !strings.Contains(string(raw), "ONLINE_STATE=") {
			out = append(out, "no ONLINE_STATE (no link counts)")
		}
	}
	if ifi, err := net.InterfaceByName(consoleLink); err == nil {
		raw, _ := os.ReadFile(fmt.Sprintf("/run/systemd/netif/links/%d", ifi.Index))
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(l, "ONLINE_STATE=") || strings.HasPrefix(l, "REQUIRED_FOR_ONLINE=") || strings.HasPrefix(l, "OPER_STATE=") {
				out = append(out, consoleLink+" "+l)
			}
		}
	}
	return strings.Join(out, ", ")
}
