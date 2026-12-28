package shell

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Wi-Fi across a suspend (39-oneplus-6t.md §16.17). With no WoWLAN
// triggers set, cfg80211 disconnects every interface as the phone suspends
// (wiphy_suspend's cfg80211_leave_all) and mac80211 stops the radio; on
// the 6T stopping it turns the Wi-Fi firmware off over QMI, whose answer
// comes over the modem's channel and calls the suspend off, so with Wi-Fi
// on the phone did not sleep. With triggers set the radio's firmware keeps
// the link in its own power save while the phone sleeps (ath10k's WoW)
// and wakes it only for what they name; a driver that cannot do it this
// time answers 1 and cfg80211 disconnects as before.
//
// The triggers: "disconnect" (deauthenticated, disassociated, the access
// point's beacons lost, its channel switching), so that the phone hears
// at once that Wi-Fi is gone and push moves to mobile data; "GTK rekey
// failure" where the radio renews the group key itself (iwd hands it the
// keys). ath10k renews none: a rekey while asleep ends with the access
// point disconnecting the phone, which "disconnect" wakes it for. Never
// the magic packet: anyone on the network could wake the phone with one.
// A radio that is the hotspot gets none: the access point stops at each
// suspend, as without WoWLAN. Power save stays on for every station (the
// kernel's default, which iwd leaves alone).

// wowlanOff is the file in the run directory that turns WoWLAN off.
const wowlanOff = "wowlan-off"

// wifiTriggers are the WoWLAN triggers the Shell sets where the radio has
// them, in this order; their names for the log.
var wifiTriggers = []uint16{unix.NL80211_WOWLAN_TRIG_DISCONNECT, unix.NL80211_WOWLAN_TRIG_GTK_REKEY_FAILURE}

var wifiTriggerNames = map[uint16]string{
	unix.NL80211_WOWLAN_TRIG_ANY:               "any",
	unix.NL80211_WOWLAN_TRIG_DISCONNECT:        "disconnect",
	unix.NL80211_WOWLAN_TRIG_MAGIC_PKT:         "magic packet",
	unix.NL80211_WOWLAN_TRIG_PKT_PATTERN:       "patterns",
	unix.NL80211_WOWLAN_TRIG_GTK_REKEY_FAILURE: "GTK rekey failure",
	unix.NL80211_WOWLAN_TRIG_EAP_IDENT_REQUEST: "EAP identity request",
	unix.NL80211_WOWLAN_TRIG_4WAY_HANDSHAKE:    "4-way handshake",
	unix.NL80211_WOWLAN_TRIG_RFKILL_RELEASE:    "rfkill release",
	unix.NL80211_WOWLAN_TRIG_TCP_CONNECTION:    "TCP connection",
	unix.NL80211_WOWLAN_TRIG_NET_DETECT:        "net detect",
}

// wiphy is a Wi-Fi radio as the suspend sees it: whether it has
// WoWLAN, the triggers it supports (can) and those set now (set), and its
// interfaces.
type wiphy struct {
	phy      uint32
	name     string
	wowlan   bool
	can, set []uint16
	ifaces   []wiphyIface
}

// wiphyIface is an interface of a radio: an access point (the hotspot) or
// not, and a station's power save.
type wiphyIface struct {
	index   int
	name    string
	ap      bool
	station bool
	ps      bool
}

// wifiNL is the nl80211 the suspend speaks (a fake in tests).
type wifiNL interface {
	radios() ([]wiphy, error)
	setWowlan(phy uint32, triggers []uint16) error
	setPowerSave(ifindex int) error
}

// wifiSleep sets the radios up before each suspend; logged is the state
// last logged, so that each is said once. While the file off is there no
// radio gets a trigger: the phone as before, to compare on the same image
// (47-6t-checklist-part1.md §14.28); it is in /run, gone at the next boot. It
// turns power save on at screen off too (wifiidle.go): psOn are the
// stations it turned it on on, by name, so that one found off again says
// whether it is the same interface (on the 6T it was off before every
// suspend, 39-oneplus-6t.md §16.19); psFailed the last failure logged.
type wifiSleep struct {
	nl       wifiNL
	off      string
	mu       sync.Mutex
	logged   string
	psOn     map[string]psMark
	psFailed string
	now      func() time.Time
}

// psMark is when the Shell turned a station's power save on, and the
// interface's index then.
type psMark struct {
	index int
	at    time.Time
}

// prepare sets every radio up for a suspend and returns the lines to log:
// what it changed beyond the triggers, and the state when it differs from
// the one logged last.
func (w *wifiSleep) prepare() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	radios, err := w.nl.radios()
	var out, state []string
	if err != nil {
		state = append(state, fmt.Sprintf("Wi-Fi radios not read (%v)", err))
	}
	off := ""
	if _, err := os.Stat(w.off); w.off != "" && err == nil {
		off = w.off
	}
	for _, r := range radios {
		st, events := w.radio(r, off)
		state = append(state, st)
		out = append(out, events...)
	}
	if s := strings.Join(state, "; "); s != w.logged {
		w.logged = s
		if s != "" {
			out = append(out, "sleep: "+s)
		}
	}
	return out
}

// radio sets one radio's triggers and its stations' power save: its state
// and what else it changed. off: the file that turns WoWLAN off, if there.
func (w *wifiSleep) radio(r wiphy, off string) (string, []string) {
	name := firstNonEmpty(r.name, fmt.Sprintf("phy%d", r.phy))
	want := wowlanWant(r)
	if off != "" {
		want = nil
	}
	var err error
	if r.wowlan && !sameTriggers(r.set, want) {
		err = w.nl.setWowlan(r.phy, want)
	}
	var st string
	switch ap := r.hotspot(); {
	case !r.wowlan:
		st = "Wi-Fi " + name + " has no WoWLAN: it disconnects at each suspend"
	case off != "" && err != nil:
		st = fmt.Sprintf("Wi-Fi %s: WoWLAN not turned off (%v)", name, err)
	case off != "":
		st = "Wi-Fi " + name + ": WoWLAN off (" + off + " is there): it disconnects at each suspend"
	case ap != "" && err != nil:
		st = fmt.Sprintf("Wi-Fi %s is the hotspot (%s): WoWLAN not turned off (%v)", name, ap, err)
	case ap != "":
		st = "Wi-Fi " + name + " is the hotspot (" + ap + "): no WoWLAN, the hotspot stops at each suspend"
	case err != nil:
		st = fmt.Sprintf("Wi-Fi %s: WoWLAN not set (%v): it disconnects at each suspend", name, err)
	case len(want) == 0:
		st = "Wi-Fi " + name + " has none of the WoWLAN triggers the Shell sets: it disconnects at each suspend"
	default:
		rekey := "no GTK rekey offload"
		if slices.Contains(r.can, unix.NL80211_WOWLAN_TRIG_GTK_REKEY_SUPPORTED) {
			rekey = "GTK rekey offloaded"
		}
		st = "Wi-Fi " + name + " stays connected while the phone sleeps (WoWLAN " + triggerNames(want) + "; " + rekey + ")"
	}
	var events []string
	for _, i := range r.ifaces {
		if !i.station {
			continue
		}
		ps, event, _ := w.stationPS(i)
		if event != "" {
			events = append(events, "sleep: "+event)
		}
		st += "; power save " + ps
	}
	return st, events
}

// stationPS turns a station's power save on where it is off: its state
// for the log, what it changed ("" nothing) and whether it failed.
func (w *wifiSleep) stationPS(i wiphyIface) (string, string, bool) {
	if i.ps {
		return "on (" + i.name + ")", "", false
	}
	if err := w.nl.setPowerSave(i.index); err != nil {
		return fmt.Sprintf("off (%s: %v)", i.name, err), "", true
	}
	now := time.Now()
	if w.now != nil {
		now = w.now()
	}
	event := "Wi-Fi power save was off on " + i.name
	switch m, ok := w.psOn[i.name]; {
	case ok && m.index == i.index:
		event += fmt.Sprintf(" again, %s after the Shell turned it on (the same interface)", now.Sub(m.at).Round(time.Second))
	case ok:
		event += fmt.Sprintf(" again: a new interface (index %d, was %d)", i.index, m.index)
	}
	if w.psOn == nil {
		w.psOn = map[string]psMark{}
	}
	w.psOn[i.name] = psMark{index: i.index, at: now}
	return "on (" + i.name + ")", event + "; turned on", false
}

// powerSave turns power save on on every station (at screen off) and
// returns the lines to log: what it changed, and a failure when it
// differs from the one logged last.
func (w *wifiSleep) powerSave() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	radios, err := w.nl.radios()
	var out, failed []string
	if err != nil {
		failed = append(failed, fmt.Sprintf("Wi-Fi radios not read (%v)", err))
	}
	for _, r := range radios {
		for _, i := range r.ifaces {
			if !i.station {
				continue
			}
			switch ps, event, bad := w.stationPS(i); {
			case bad:
				failed = append(failed, "Wi-Fi power save "+ps)
			case event != "":
				out = append(out, event)
			}
		}
	}
	if f := strings.Join(failed, "; "); f != w.psFailed {
		w.psFailed = f
		if f != "" {
			out = append(out, f)
		}
	}
	return out
}

// wowlanWant: the triggers the radio gets, of wifiTriggers those it has;
// none for the hotspot.
func wowlanWant(r wiphy) []uint16 {
	if !r.wowlan || r.hotspot() != "" {
		return nil
	}
	var out []uint16
	for _, t := range wifiTriggers {
		if slices.Contains(r.can, t) {
			out = append(out, t)
		}
	}
	return out
}

// hotspot is the radio's access point interface, "" for none.
func (r wiphy) hotspot() string {
	for _, i := range r.ifaces {
		if i.ap {
			return i.name
		}
	}
	return ""
}

func sameTriggers(a, b []uint16) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func triggerNames(ts []uint16) string {
	names := make([]string, 0, len(ts))
	for _, t := range ts {
		names = append(names, firstNonEmpty(wifiTriggerNames[t], fmt.Sprintf("trigger %d", t)))
	}
	return strings.Join(names, ", ")
}

// kernelWifi is nl80211 itself.
type kernelWifi struct{}

// wifiNLWait bounds each answer: the kernel answers at once, and the
// suspend must not hang on a socket.
const wifiNLWait = 2 * time.Second

func wifiNL80211() (int, uint16, error) {
	fd, id, err := nl80211()
	if err != nil {
		return -1, 0, err
	}
	tv := unix.NsecToTimeval(wifiNLWait.Nanoseconds())
	_ = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv)
	return fd, id, nil
}

// radios: each radio's WoWLAN support (the split GET_WIPHY dump, where it
// comes in one of several messages), its triggers set (GET_WOWLAN) and
// its interfaces (the GET_INTERFACE dump), with each station's power save
// (GET_POWER_SAVE).
func (kernelWifi) radios() ([]wiphy, error) {
	fd, id, err := wifiNL80211()
	if errors.Is(err, syscall.ENOENT) {
		// No nl80211: cfg80211 is not loaded, there is no radio.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	var out []wiphy
	at := map[uint32]int{}
	err = genlDump(fd, id, unix.NL80211_CMD_GET_WIPHY, nlAttr(unix.NL80211_ATTR_SPLIT_WIPHY_DUMP, nil), func(a map[uint16][]byte) {
		phy, ok := nlU32(a[unix.NL80211_ATTR_WIPHY])
		if !ok {
			return
		}
		if _, seen := at[phy]; !seen {
			at[phy] = len(out)
			out = append(out, wiphy{phy: phy})
		}
		parseWiphy(&out[at[phy]], a)
	})
	if err != nil {
		return nil, err
	}
	for i := range out {
		if !out[i].wowlan {
			continue
		}
		a, err := genlRequest(fd, id, unix.NL80211_CMD_GET_WOWLAN, wiphyAttr(out[i].phy))
		if err != nil {
			return nil, fmt.Errorf("WoWLAN of phy%d: %w", out[i].phy, err)
		}
		out[i].set = nlTypes(a[unix.NL80211_ATTR_WOWLAN_TRIGGERS])
	}
	var ifaces []map[uint16][]byte
	if err := genlDump(fd, id, unix.NL80211_CMD_GET_INTERFACE, nil, func(a map[uint16][]byte) { ifaces = append(ifaces, a) }); err != nil {
		return nil, err
	}
	for _, a := range ifaces {
		phy, _ := nlU32(a[unix.NL80211_ATTR_WIPHY])
		i, ok := parseIface(a)
		if _, known := at[phy]; !ok || !known {
			continue
		}
		if i.station {
			p, err := genlRequest(fd, id, unix.NL80211_CMD_GET_POWER_SAVE, ifindexAttr(i.index))
			if err != nil {
				return nil, fmt.Errorf("power save of %s: %w", i.name, err)
			}
			ps, _ := nlU32(p[unix.NL80211_ATTR_PS_STATE])
			i.ps = ps == unix.NL80211_PS_ENABLED
		}
		out[at[phy]].ifaces = append(out[at[phy]].ifaces, i)
	}
	return out, nil
}

func parseWiphy(r *wiphy, a map[uint16][]byte) {
	if n := strings.TrimRight(string(a[unix.NL80211_ATTR_WIPHY_NAME]), "\x00"); n != "" {
		r.name = n
	}
	if sup, ok := a[unix.NL80211_ATTR_WOWLAN_TRIGGERS_SUPPORTED]; ok {
		r.wowlan, r.can = true, nlTypes(sup)
	}
}

func parseIface(a map[uint16][]byte) (wiphyIface, bool) {
	index, ok := nlU32(a[unix.NL80211_ATTR_IFINDEX])
	if !ok {
		return wiphyIface{}, false
	}
	t, _ := nlU32(a[unix.NL80211_ATTR_IFTYPE])
	return wiphyIface{
		index:   int(index),
		name:    strings.TrimRight(string(a[unix.NL80211_ATTR_IFNAME]), "\x00"),
		ap:      t == unix.NL80211_IFTYPE_AP,
		station: t == unix.NL80211_IFTYPE_STATION,
	}, true
}

func (kernelWifi) setWowlan(phy uint32, triggers []uint16) error {
	fd, id, err := wifiNL80211()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_, err = genlRequest(fd, id, unix.NL80211_CMD_SET_WOWLAN, wowlanAttrs(phy, triggers))
	return err
}

func (kernelWifi) setPowerSave(ifindex int) error {
	fd, id, err := wifiNL80211()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_, err = genlRequest(fd, id, unix.NL80211_CMD_SET_POWER_SAVE, powerSaveAttrs(ifindex))
	return err
}

// wowlanAttrs: the radio and its triggers, all flags, nested as iw nests
// them; none turns WoWLAN off.
func wowlanAttrs(phy uint32, triggers []uint16) []byte {
	b := wiphyAttr(phy)
	if len(triggers) == 0 {
		return b
	}
	var t []byte
	for _, tr := range triggers {
		t = append(t, nlAttr(tr, nil)...)
	}
	return append(b, nlAttr(unix.NL80211_ATTR_WOWLAN_TRIGGERS, t)...)
}

func powerSaveAttrs(ifindex int) []byte {
	return append(ifindexAttr(ifindex), nlAttr(unix.NL80211_ATTR_PS_STATE, binary.NativeEndian.AppendUint32(nil, unix.NL80211_PS_ENABLED))...)
}

func wiphyAttr(phy uint32) []byte {
	return nlAttr(unix.NL80211_ATTR_WIPHY, binary.NativeEndian.AppendUint32(nil, phy))
}

func nlU32(b []byte) (uint32, bool) {
	if len(b) != 4 {
		return 0, false
	}
	return binary.NativeEndian.Uint32(b), true
}

// nlTypes are the types of a nested attribute's attributes, in order;
// empty, not nil, for a nest with none.
func nlTypes(b []byte) []uint16 {
	out := []uint16{}
	for len(b) >= unix.SizeofNlAttr {
		l := int(binary.NativeEndian.Uint16(b))
		if l < unix.SizeofNlAttr || l > len(b) {
			break
		}
		out = append(out, binary.NativeEndian.Uint16(b[2:])&^(unix.NLA_F_NESTED|unix.NLA_F_NET_BYTEORDER))
		b = b[min((l+3)&^3, len(b)):]
	}
	return out
}
