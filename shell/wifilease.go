package shell

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// The Wi-Fi station's DHCP lease across suspends (39-oneplus-6t.md
// §16.17, 28-battery.md §3). iwd 3.12 runs DHCP itself (main.conf's
// EnableNetworkConfiguration) with the ell it bundles, whose renewal time
// T1 is a relative timerfd on CLOCK_MONOTONIC armed at the ACK (ell
// dhcp.c dhcp_client_rx_message, timeout.c): that clock stops while the
// phone sleeps, so T1 comes that much later, not at the resume. The
// router counts the lease in its own time: with Wi-Fi connected asleep
// (wifisleep.go) a phone that sleeps most of the day lets it run out long
// before iwd asks again, and the router may give the address to another
// device while the phone still uses it. iwd renews a lease only by
// connecting again (Network.Connect on the network it is on answers at
// once and does nothing; after a roam netconfig_reconfigure leaves DHCP
// alone), so after a resume where the time since the ACK, asleep
// included, passed T1 while iwd's timer has not, the Shell has the station
// leave the network and join it again: with the screen off (or on, once
// the router's lease is over), never during a call or with the hotspot up.
//
// The lease is read from the kernel: iwd writes the address with the
// lease's lifetime as its valid_lft, and again at each renewal; the
// kernel ages it in jiffies, which stop asleep too, and its tstamp is when
// it was last written, in time awake since boot. So the lease is what is
// left of it plus the time awake since then, and T1 half of it (ell's
// value where the server names none). The time asleep since then is what
// the boot clock gained on the monotonic one, from the Shell's note of
// that lead at each resume.

// leaseSettle: what a resume's wake brings (a call ringing) reaches the
// Shell within it, before the lease is looked at.
const leaseSettle = 3 * time.Second

// leaseAddr is the station's IPv4 address with a lifetime: valid is what
// is left of it, written when iwd last wrote it (on the monotonic clock).
type leaseAddr struct {
	addr           string
	valid, written time.Duration
}

// leaseKernel is what the lease check reads of the kernel (a fake in
// tests): the monotonic and boot clocks, and the interface's address.
type leaseKernel interface {
	clocks() (mono, boot time.Duration)
	address(ifname string) (leaseAddr, bool, error)
}

// leaseMark is the boot clock's lead on the monotonic one as of a resume
// at mono.
type leaseMark struct{ mono, lead time.Duration }

// wifiLease keeps the marks since the lease was written (and the one
// before) and the lease whose renewal was put off and said so, to say it
// once.
type wifiLease struct {
	k      leaseKernel
	settle time.Duration
	mu     sync.Mutex
	base   time.Duration
	marks  []leaseMark
	held   time.Duration
}

// leaseMarksMax bounds the marks while no lease is read (Wi-Fi off and a
// resume each minute for a flip's outer display).
const leaseMarksMax = 4096

func newWifiLease(k leaseKernel, settle time.Duration) *wifiLease {
	mono, boot := k.clocks()
	return &wifiLease{k: k, settle: settle, base: boot - mono, held: -1}
}

// resumed notes the lead as the phone resumes.
func (w *wifiLease) resumed() {
	mono, boot := w.k.clocks()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.marks) == leaseMarksMax {
		w.base, w.marks = w.marks[0].lead, w.marks[1:]
	}
	w.marks = append(w.marks, leaseMark{mono, boot - mono})
}

// leadAt is the lead at mono: the last resume's before it. The kernel
// writes no address while the phone sleeps.
func (w *wifiLease) leadAt(mono time.Duration) time.Duration {
	lead := w.base
	for _, m := range w.marks {
		if m.mono > mono {
			break
		}
		lead = m.lead
	}
	return lead
}

// leaseState is a lease as the check found it: when it was written, its
// length, T1, and the time since, awake and asleep.
type leaseState struct {
	ifname, addr                      string
	written, lease, t1, awake, asleep time.Duration
}

func (l leaseState) since() time.Duration { return l.awake + l.asleep }

// check reads the lease on ifname's address; due: the time since it was
// written passed T1 while the time awake, which iwd's timer counts, has
// not.
func (w *wifiLease) check(ifname string) (leaseState, bool, error) {
	a, ok, err := w.k.address(ifname)
	if err != nil || !ok {
		return leaseState{}, false, err
	}
	mono, boot := w.k.clocks()
	w.mu.Lock()
	defer w.mu.Unlock()
	l := leaseState{ifname: ifname, addr: a.addr, written: a.written, awake: max(mono-a.written, 0)}
	l.asleep = max(boot-mono-w.leadAt(a.written), 0)
	l.lease = a.valid + l.awake
	l.t1 = l.lease / 2
	for len(w.marks) > 1 && w.marks[1].mono <= a.written {
		w.base, w.marks = w.marks[0].lead, w.marks[1:]
	}
	return l, l.awake < l.t1 && l.since() >= l.t1, nil
}

// holdOnce: whether the lease's renewal put off is the first time for
// this lease.
func (w *wifiLease) holdOnce(l leaseState) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.held == l.written {
		return false
	}
	w.held = l.written
	return true
}

func (l leaseState) String() string {
	return fmt.Sprintf("the DHCP lease on %s (%s, %s; renewal due after %s) was granted %s ago, %s of it asleep, which iwd's timer does not count",
		l.ifname, l.addr, l.lease.Round(time.Second), l.t1.Round(time.Second), l.since().Round(time.Second), l.asleep.Round(time.Second))
}

// leaseRenewer is a Wi-Fi station that can join its network again
// (iwdRadio); it names the network.
type leaseRenewer interface {
	reconnect() (string, error)
}

// checkLease looks at the Wi-Fi station's lease after a resume, off the
// loop; the phone stays awake until it is done.
func (c *Core) checkLease() {
	s := &c.sleep
	w := s.lease
	r, ok := c.wifi.(leaseRenewer)
	if w == nil || !ok || s.renewing {
		return
	}
	s.renewing = true
	link := c.wifi.link
	go func() {
		line := c.renewLease(w, link, r)
		c.Post(func() {
			s.renewing = false
			if line != "" {
				c.screenLog("%s", line)
			}
		})
	}()
}

// renewLease renews the station's lease if it is due and nothing holds
// it; the line to log.
func (c *Core) renewLease(w *wifiLease, link func() (wifiLink, error), r leaseRenewer) string {
	time.Sleep(w.settle)
	l, err := link()
	if err != nil || l.ifname == "" {
		return ""
	}
	st, due, err := w.check(l.ifname)
	if err != nil || !due {
		return ""
	}
	hold := make(chan string, 1)
	c.Post(func() { hold <- c.leaseHold(st) })
	if why := <-hold; why != "" {
		if w.holdOnce(st) {
			return "wifi: " + st.String() + "; not renewed now (" + why + ")"
		}
		return ""
	}
	ssid, err := r.reconnect()
	if err != nil {
		return fmt.Sprintf("wifi: %s; joining %q again to renew it failed (%v)", st, ssid, err)
	}
	return fmt.Sprintf("wifi: %s; renewed by joining %q again", st, ssid)
}

// leaseHold is what puts the renewal off, "" for nothing: a call (one over
// Wi-Fi would drop), the hotspot, or the screen on while the router's lease
// still runs.
func (c *Core) leaseHold(l leaseState) string {
	switch {
	case c.anyCall() || c.ringing():
		return "call"
	case c.hotspot.on:
		return "hotspot on"
	case !c.screen.off && l.since() < l.lease:
		return "screen on"
	}
	return ""
}

// kernelLease is the kernel itself.
type kernelLease struct{}

func (kernelLease) clocks() (time.Duration, time.Duration) {
	var m, b unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &m)
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &b)
	return time.Duration(m.Nano()), time.Duration(b.Nano())
}

// address dumps the IPv4 addresses (RTM_GETADDR) and takes ifname's with
// a lifetime: iwd's from DHCP, not a static one (forever).
func (kernelLease) address(ifname string) (leaseAddr, bool, error) {
	ifc, err := net.InterfaceByName(ifname)
	if err != nil {
		return leaseAddr{}, false, err
	}
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return leaseAddr{}, false, err
	}
	defer unix.Close(fd)
	tv := unix.NsecToTimeval(wifiNLWait.Nanoseconds())
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	msg := make([]byte, unix.SizeofNlMsghdr+unix.SizeofIfAddrmsg)
	binary.NativeEndian.PutUint32(msg[0:], uint32(len(msg)))
	binary.NativeEndian.PutUint16(msg[4:], unix.RTM_GETADDR)
	binary.NativeEndian.PutUint16(msg[6:], unix.NLM_F_REQUEST|unix.NLM_F_DUMP)
	binary.NativeEndian.PutUint32(msg[8:], 1)
	msg[unix.SizeofNlMsghdr] = unix.AF_INET
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return leaseAddr{}, false, err
	}
	var out leaseAddr
	found := false
	buf := make([]byte, 1<<16)
	for {
		n, _, err := unix.Recvfrom(fd, buf, 0)
		if err != nil {
			return leaseAddr{}, false, err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return leaseAddr{}, false, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case unix.NLMSG_ERROR:
				if len(m.Data) >= 4 {
					if code := int32(binary.NativeEndian.Uint32(m.Data)); code != 0 {
						return leaseAddr{}, false, syscall.Errno(-code)
					}
				}
				return leaseAddr{}, false, errors.New("netlink error")
			case unix.NLMSG_DONE:
				return out, found, nil
			case unix.RTM_NEWADDR:
				if a, ok := parseLeaseAddr(m.Data, ifc.Index); ok && !found {
					out, found = a, true
				}
			}
		}
	}
}

// parseLeaseAddr reads an RTM_NEWADDR: ifindex's IPv4 address, if it has
// a lifetime. The cache info's tstamp is in hundredths of a second.
func parseLeaseAddr(b []byte, ifindex int) (leaseAddr, bool) {
	if len(b) < unix.SizeofIfAddrmsg || b[0] != unix.AF_INET || int(binary.NativeEndian.Uint32(b[4:])) != ifindex {
		return leaseAddr{}, false
	}
	a := nlAttrs(b[unix.SizeofIfAddrmsg:])
	ip := a[unix.IFA_LOCAL]
	if len(ip) != 4 {
		ip = a[unix.IFA_ADDRESS]
	}
	ci := a[unix.IFA_CACHEINFO]
	if len(ip) != 4 || len(ci) < unix.SizeofIfaCacheinfo {
		return leaseAddr{}, false
	}
	valid := binary.NativeEndian.Uint32(ci[4:])
	if valid == ^uint32(0) {
		return leaseAddr{}, false
	}
	return leaseAddr{
		addr:    net.IP(ip).String(),
		valid:   time.Duration(valid) * time.Second,
		written: time.Duration(binary.NativeEndian.Uint32(ci[12:])) * 10 * time.Millisecond,
	}, true
}
