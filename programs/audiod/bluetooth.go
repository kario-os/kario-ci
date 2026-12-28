package audiod

import (
	"cmp"
	"context"
	"errors"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/audio/route"
)

// Bluetooth headsets (20-audio.md §12.5): bluez-alsa's daemon (bluealsa)
// is the phone's A2DP source; a headset connected over A2DP is a PCM of
// its ALSA plugin, which audiod plays to with aplay as to a USB device.
// audiod hears of them from bluealsa on the system bus and names them by
// their alias in BlueZ.
const (
	bluealsaName    = "org.bluealsa"
	bluealsaPath    = "/org/bluealsa"
	bluealsaManager = bluealsaName + ".Manager1"
	bluealsaPCM     = bluealsaName + ".PCM1"
	bluezName       = "org.bluez"
	bluezDevice     = bluezName + ".Device1"
	// btVolumeMax is AVRCP's full volume, the top of a PCM's Volume.
	btVolumeMax = 127
)

// btEcho is how long after audiod sets a headset's volume a change
// bluealsa reports is the answer to it: bluealsa's own at once, then the
// headset's over AVRCP, rounded to the headset's steps.
var btEcho = time.Second

// btHeadset is a device bluealsa plays to over A2DP.
type btHeadset struct {
	addr  string          // its address, AA:BB:CC:DD:EE:FF
	dev   dbus.ObjectPath // its object in BlueZ
	codec string          // SBC, as bluealsa says
	pcm   dbus.ObjectPath // its PCM in bluealsa
	// volume: the PCM's (0..btVolumeMax), when it has one (hasVolume);
	// soft: bluealsa scales the samples by it itself and hears nothing of
	// the headset's (SoftVolume: bluealsa without --a2dp-volume).
	volume          int
	hasVolume, soft bool
}

// btVolume is a headset's own volume (AVRCP's absolute volume) as
// audiod knows it, its PCM's Volume in bluealsa with --a2dp-volume:
// the headset's buttons change it, and a volume set on the PCM reaches
// the headset. Until a headset says its volume, bluealsa holds full
// scale for it and the mixer sets media's volume: one without AVRCP's
// absolute volume never does.
type btVolume struct {
	pcm  dbus.ObjectPath
	soft bool
	// own: the headset has said its volume, so media's volume on it is
	// the headset's; set: the headset has it, so the mixer leaves it.
	own, set bool
	// step: the PCM's volume last heard or set; sent: the one audiod set
	// last, since the headset's buttons last changed it; want: the one to
	// set. -1 none.
	step, sent, want int
	echo             time.Time // the end of the answer to the last set
}

// btStep is a PCM's Volume as a step of AVRCP's: its first channel's
// (bluealsa gives a headset the same on both), without the mute bit.
func btStep(v uint16) int { return int(v>>8) & btVolumeMax }

// btStepOf is media's volume as AVRCP's step, btLevel back.
func btStepOf(v float64) int { return int(math.Round(max(0, min(1, v)) * btVolumeMax)) }

func btLevel(step int) float64 { return float64(step) / btVolumeMax }

func btPCM(addr string) string { return "bluealsa:DEV=" + addr + ",PROFILE=a2dp" }

func btID(addr string) string { return "bt:" + addr }

// btAddress is the address of a BlueZ device object
// (/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF), "" when it is none.
func btAddress(dev dbus.ObjectPath) string {
	s := string(dev)
	hex, ok := strings.CutPrefix(s[strings.LastIndexByte(s, '/')+1:], "dev_")
	parts := strings.Split(hex, "_")
	if !ok || len(parts) != 6 {
		return ""
	}
	for _, p := range parts {
		if len(p) != 2 || strings.Trim(strings.ToUpper(p), "0123456789ABCDEF") != "" {
			return ""
		}
	}
	return strings.ToUpper(strings.Join(parts, ":"))
}

// btHeadsets are the PCMs of bluealsa's GetPCMs that play to a device:
// the phone's end of an A2DP link is the source, its PCM the sink audio
// is written to. Its other PCMs (a phone sending to it, a call's) are
// not outputs of this phone.
func btHeadsets(pcms map[dbus.ObjectPath]map[string]dbus.Variant) []btHeadset {
	var out []btHeadset
	for pcm, props := range pcms {
		transport, _ := props["Transport"].Value().(string)
		mode, _ := props["Mode"].Value().(string)
		dev, _ := props["Device"].Value().(dbus.ObjectPath)
		codec, _ := props["Codec"].Value().(string)
		volume, hasVolume := props["Volume"].Value().(uint16)
		soft, _ := props["SoftVolume"].Value().(bool)
		addr := btAddress(dev)
		if transport != "A2DP-source" || mode != "sink" || addr == "" {
			continue
		}
		out = append(out, btHeadset{addr: addr, dev: dev, codec: codec, pcm: pcm, volume: btStep(volume), hasVolume: hasVolume, soft: soft})
	}
	slices.SortFunc(out, func(a, b btHeadset) int {
		return cmp.Or(strings.Compare(a.addr, b.addr), strings.Compare(string(a.pcm), string(b.pcm)))
	})
	return slices.CompactFunc(out, func(a, b btHeadset) bool { return a.addr == b.addr })
}

// bluetooth takes bluealsa's headsets: new ones are plugged, named by
// name (their alias, "" when BlueZ does not say), gone ones unplugged.
// An A2DP headset plays media alone (route.Output.MediaOnly): it has no
// microphone without HFP.
func (o *outputs) bluetooth(hs []btHeadset, name func(btHeadset) string) {
	seen := map[string]bool{}
	for _, h := range hs {
		id := btID(h.addr)
		seen[id] = true
		o.mu.Lock()
		_, ok := o.pol.Get(id)
		o.mu.Unlock()
		if ok {
			continue
		}
		n := name(h)
		b := &btVolume{pcm: h.pcm, soft: h.soft, step: -1, sent: -1, want: -1}
		if h.hasVolume {
			// Anything but bluealsa's full scale is the headset's.
			b.step, b.own = h.volume, !h.soft && h.volume != btVolumeMax
		}
		o.logf("phone-audiod: Bluetooth headset %s %q over A2DP (%s), its volume %d (own %v, bluealsa's %v)", h.addr, n, h.codec, b.step, b.own, b.soft)
		o.mu.Lock()
		o.bt[id] = b
		o.mu.Unlock()
		o.plug(route.Output{ID: id, Kind: route.Bluetooth, Name: n, MediaOnly: true, PCM: btPCM(h.addr), Key: id})
	}
	o.mu.Lock()
	var gone []string
	for _, out := range o.pol.Outputs() {
		if out.Kind == route.Bluetooth && !out.Sim && !seen[out.ID] {
			gone = append(gone, out.ID)
		}
	}
	o.mu.Unlock()
	for _, id := range gone {
		o.unplug(id)
	}
}

// btCall bounds a call to bluealsa or BlueZ: one that stops answering
// holds up the headsets' changes, not the mixer.
func btCall(o dbus.BusObject, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return o.CallWithContext(ctx, method, dbus.FlagNoAutoStart, args...)
}

// btScan is bluealsa's headsets now: none while it is not running (the
// bus says NameHasNoOwner to a call that may not start it).
func btScan(bus *dbus.Conn) ([]btHeadset, error) {
	var pcms map[dbus.ObjectPath]map[string]dbus.Variant
	err := btCall(bus.Object(bluealsaName, bluealsaPath), bluealsaManager+".GetPCMs").Store(&pcms)
	var de dbus.Error
	if errors.As(err, &de) && (de.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" || de.Name == "org.freedesktop.DBus.Error.ServiceUnknown") {
		return nil, nil
	}
	return btHeadsets(pcms), err
}

// btAlias is a device's name as BlueZ has it: the alias the user sees in
// Settings › Bluetooth.
func btAlias(bus *dbus.Conn, h btHeadset) (string, error) {
	var v dbus.Variant
	if err := btCall(bus.Object(bluezName, h.dev), "org.freedesktop.DBus.Properties.Get", bluezDevice, "Alias").Store(&v); err != nil {
		return "", err
	}
	s, _ := v.Value().(string)
	return s, nil
}

// followBluealsa takes bluealsa's headsets at once and again at each PCM
// it adds or removes and each time it starts or stops, and their
// volumes, until the bus connection ends; then it has none.
func (o *outputs) followBluealsa(bus *dbus.Conn) error {
	defer o.bluetooth(nil, nil)
	for _, m := range []string{"PCMAdded", "PCMRemoved"} {
		if err := bus.AddMatchSignal(dbus.WithMatchInterface(bluealsaManager), dbus.WithMatchMember(m)); err != nil {
			return err
		}
	}
	if err := bus.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, bluealsaName)); err != nil {
		return err
	}
	if err := bus.AddMatchSignal(dbus.WithMatchSender(bluealsaName), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"),
		dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchArg(0, bluealsaPCM)); err != nil {
		return err
	}
	ch := make(chan *dbus.Signal, 64)
	bus.Signal(ch)
	defer bus.RemoveSignal(ch)
	stop := make(chan struct{})
	defer close(stop)
	go o.setBTVolumes(bus, stop)
	// owner: bluealsa's connection, the one whose volumes count (a signal
	// sent to audiod alone bypasses the match).
	owner := ""
	scan := func() {
		owner = ""
		_ = btCall(bus.BusObject(), "org.freedesktop.DBus.GetNameOwner", bluealsaName).Store(&owner)
		hs, err := btScan(bus)
		if err != nil {
			o.logf("phone-audiod: Bluetooth headsets: %v", err)
			return
		}
		o.bluetooth(hs, func(h btHeadset) string {
			name, err := btAlias(bus, h)
			if err != nil {
				o.logf("phone-audiod: the name of Bluetooth headset %s: %v", h.addr, err)
			}
			return name
		})
	}
	scan()
	// godbus closes the channel when the connection ends.
	for s := range ch {
		switch s.Name {
		case bluealsaManager + ".PCMAdded", bluealsaManager + ".PCMRemoved", "org.freedesktop.DBus.NameOwnerChanged":
			scan()
		case "org.freedesktop.DBus.Properties.PropertiesChanged":
			if s.Sender != owner || owner == "" || len(s.Body) < 2 {
				continue
			}
			changed, _ := s.Body[1].(map[string]dbus.Variant)
			if v, ok := changed["Volume"].Value().(uint16); ok {
				o.btHeard(s.Path, btStep(v))
			}
		}
	}
	return nil
}

// btWant is media's volume v for a headset with its own: set on its PCM
// (setBTVolumes) unless the headset has it or was last asked for it
// (one that rounds to its own steps answers with another). With o.mu.
func (o *outputs) btWant(b *btVolume, v float64) {
	s := btStepOf(v)
	asked := b.want
	if asked < 0 {
		asked = b.sent
	}
	switch {
	case s == asked:
	case s == b.step:
		b.want, b.set = -1, true
	default:
		b.want = s
		select {
		case o.btSet <- struct{}{}:
		default:
		}
	}
}

// btHeard takes the volume bluealsa reports for a PCM: the answer to the
// last one audiod set while btEcho lasts, else the headset's. The
// headset's first says it has a volume of its own, which then takes the
// output's media volume (applyVolume); each one after it is the
// headset's buttons': media's volume on that output, which the Shell
// keeps and shows (headset_volume). None is set back on the headset.
func (o *outputs) btHeard(pcm dbus.ObjectPath, step int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, b := range o.bt {
		if b.pcm != pcm || b.soft || step == b.step {
			continue
		}
		b.step = step
		out, ok := o.pol.Get(id)
		switch {
		case time.Now().Before(b.echo) || !ok:
		case !b.own:
			b.own = true
			o.logf("phone-audiod: Bluetooth headset %s has a volume of its own (%d of %d): media's volume on it goes there", id, step, btVolumeMax)
			o.applyVolume()
			o.tell("")
		default:
			v := btLevel(step)
			b.sent, b.set = -1, true
			o.vols[out.Key] = v
			o.logf("phone-audiod: Bluetooth headset %s set its volume to %d of %d", id, step, btVolumeMax)
			o.applyVolume()
			view := o.view()
			view.HeadsetVolume = &headsetVolume{Output: id, Level: v}
			if o.changed != nil {
				o.changed(view)
			}
		}
	}
}

// setBTVolumes sets on bluealsa's PCMs the volumes btWant asks for, each
// headset's latest, until stop: off o.mu, as bluealsa may take its time
// to answer. Once one is set, the mixer leaves media's volume on that
// headset to it.
func (o *outputs) setBTVolumes(bus *dbus.Conn, stop <-chan struct{}) {
	type set struct {
		id   string
		pcm  dbus.ObjectPath
		step int
	}
	for {
		select {
		case <-stop:
			return
		case <-o.btSet:
		}
		var sets []set
		o.mu.Lock()
		for id, b := range o.bt {
			if b.want >= 0 {
				sets = append(sets, set{id, b.pcm, b.want})
				b.step, b.sent, b.want, b.echo = b.want, b.want, -1, time.Now().Add(btEcho)
			}
		}
		o.mu.Unlock()
		for _, s := range sets {
			q := uint16(s.step<<8 | s.step)
			err := btCall(bus.Object(bluealsaName, s.pcm), "org.freedesktop.DBus.Properties.Set", bluealsaPCM, "Volume", dbus.MakeVariant(q)).Err
			o.mu.Lock()
			if b := o.bt[s.id]; b != nil && b.pcm == s.pcm {
				switch {
				case err != nil:
					o.logf("phone-audiod: the volume of Bluetooth headset %s: %v", s.id, err)
					b.step, b.sent = -1, -1
				case !b.set:
					b.set = true
					o.applyVolume()
				}
			}
			o.mu.Unlock()
		}
	}
}

// watchBluetooth follows bluealsa over the system bus, connecting again
// when the bus goes.
func (o *outputs) watchBluetooth(dial func() (*dbus.Conn, error)) {
	said := ""
	for {
		bus, err := dial()
		if err == nil {
			err = o.followBluealsa(bus)
			bus.Close()
		}
		if err != nil && err.Error() != said {
			log.Printf("phone-audiod: no Bluetooth headsets: %v", err)
			said = err.Error()
		}
		time.Sleep(10 * time.Second)
	}
}
