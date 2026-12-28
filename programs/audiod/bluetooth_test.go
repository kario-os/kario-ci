package audiod

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/hifi"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

const (
	budsAddr = "00:1B:66:A1:B2:C3"
	budsDev  = dbus.ObjectPath("/org/bluez/hci0/dev_00_1B_66_A1_B2_C3")
	budsPCM  = dbus.ObjectPath("/org/bluealsa/hci0/dev_00_1B_66_A1_B2_C3/a2dpsrc/sink")
	budsID   = "bt:" + budsAddr
)

func pcmProps(dev dbus.ObjectPath, transport, mode string) map[string]dbus.Variant {
	return map[string]dbus.Variant{"Device": dbus.MakeVariant(dev), "Transport": dbus.MakeVariant(transport),
		"Mode": dbus.MakeVariant(mode), "Codec": dbus.MakeVariant("SBC"), "Sequence": dbus.MakeVariant(uint32(1))}
}

func TestBTAddress(t *testing.T) {
	for _, c := range []struct {
		dev  dbus.ObjectPath
		want string
	}{
		{budsDev, budsAddr},
		{"/org/bluez/hci1/dev_aa_bb_cc_dd_ee_ff", "AA:BB:CC:DD:EE:FF"},
		{"/org/bluez/hci0", ""},
		{"/org/bluez/hci0/dev_00_1B_66_A1_B2", ""},
		{"/org/bluez/hci0/dev_00_1B_66_A1_B2_XY", ""},
		{"/org/bluez/hci0/dev_00_1B_66_A1_B2_C3_", ""},
		{"", ""},
	} {
		if got := btAddress(c.dev); got != c.want {
			t.Errorf("%s: %q, want %q", c.dev, got, c.want)
		}
	}
}

// Only the PCMs the phone plays to a headset through are outputs: not a
// phone sending to this one (A2DP sink) nor a call's (HFP), one for each
// device.
func TestBTHeadsets(t *testing.T) {
	other := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	pcms := map[dbus.ObjectPath]map[string]dbus.Variant{}
	pcms[budsPCM] = pcmProps(budsDev, "A2DP-source", "sink")
	// Muted, at 64 of 127 on both channels.
	pcms[budsPCM]["Volume"] = dbus.MakeVariant(uint16((0x80|64)<<8 | 0x80 | 64))
	pcms["/org/bluealsa/hci1/dev_00_1B_66_A1_B2_C3/a2dpsrc/sink"] = pcmProps("/org/bluez/hci1/dev_00_1B_66_A1_B2_C3", "A2DP-source", "sink")
	pcms["/org/bluealsa/hci0/dev_AA_BB_CC_DD_EE_FF/a2dpsnk/source"] = pcmProps(other, "A2DP-sink", "source")
	pcms["/org/bluealsa/hci0/dev_AA_BB_CC_DD_EE_FF/hfpag/sink"] = pcmProps(other, "HFP-AG", "sink")
	pcms["/org/bluealsa/hci0/x/a2dpsrc/sink"] = pcmProps("/org/bluez/hci0/x", "A2DP-source", "sink")
	pcms["/org/bluealsa/hci0/y/a2dpsrc/sink"] = map[string]dbus.Variant{"Transport": dbus.MakeVariant("A2DP-source")}
	got := btHeadsets(pcms)
	if len(got) != 1 || got[0].addr != budsAddr || got[0].codec != "SBC" || got[0].pcm != budsPCM || got[0].volume != 64 || !got[0].hasVolume || got[0].soft {
		t.Fatalf("%+v", got)
	}
	if got := btHeadsets(nil); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// An A2DP headset is an output of its own: media and a ringtone on its
// aplay (never a track at its own format), no call; going while music
// plays on it pauses the music, and its aplay is stopped.
func TestBluetoothOutputs(t *testing.T) {
	base := &alsaSink{device: "plughw:0,0", base: "plughw:0,0"}
	o, m, _ := newTestOutputs(base, nil)
	var seen views
	o.changed = seen.add
	track, _ := audio.NewSynth(audio.DemoTracks()[0])
	m.Play("com.phone.music", "a", audio.Media, track)
	o.SetVolume("", 0.8)
	named := 0
	o.bluetooth([]btHeadset{{addr: budsAddr, dev: budsDev, codec: "SBC"}}, func(h btHeadset) string { named++; return "Kario Buds" })
	v := o.View()
	if v.Media != budsID || v.Volume != safeLevel || m.Volume(audio.Media) != safeLevel || v.Absolute {
		t.Fatalf("%+v", v)
	}
	out := v.Outputs[len(v.Outputs)-1]
	if out.ID != budsID || out.Kind != route.Bluetooth || out.Name != "Kario Buds" || !out.MediaOnly || out.Mic || out.Modem || out.HWVolume ||
		out.PCM != "bluealsa:DEV="+budsAddr+",PROFILE=a2dp" || out.Key != budsID || out.Sim {
		t.Fatalf("%+v", out)
	}
	if v.Call != route.Speaker || v.ModemCall != route.Speaker || !slices.Equal(v.Ring, []string{route.Speaker, budsID}) {
		t.Fatalf("%+v", v)
	}
	// The same headset again: nothing new, not named again.
	o.bluetooth([]btHeadset{{addr: budsAddr, dev: budsDev}}, func(btHeadset) string { named++; return "" })
	seen.mu.Lock()
	events := len(seen.got)
	seen.mu.Unlock()
	if named != 1 || events != 1 {
		t.Fatalf("named %d times, %d events", named, events)
	}

	got := o.targets(audio.Media, false)
	bt, ok := got[0].(*alsaSink)
	if len(got) != 1 || !ok || bt.Name() != "alsa:bluealsa:DEV="+budsAddr+",PROFILE=a2dp" || !bt.mixed {
		t.Fatal(got)
	}
	if c := bt.Caps(); c.Any || len(c.Alts) > 0 {
		t.Fatalf("a headset takes tracks at their own format: %+v", c)
	}
	if hifi.Negotiate(hifi.Format{Rate: 96000, Bits: 24, Channels: 2}, bt.Caps(), 1, hifi.DSDAuto).Mode != hifi.ModeMixer {
		t.Fatal("music past the mixer")
	}
	if got := o.targets(audio.Ring, false); len(got) != 2 || got[0] != base || got[1] != bt {
		t.Fatal(got)
	}
	if got := o.targets(audio.Call, false); len(got) != 1 || got[0] != base {
		t.Fatal(got)
	}

	o.bluetooth(nil, nil)
	if s := media(t, m); s.State != ui.PlayPaused {
		t.Fatalf("%+v", s)
	}
	if v := o.View(); v.Media != route.Speaker || m.Volume(audio.Media) != 0.8 || len(v.Outputs) != 1 {
		t.Fatalf("%+v", v)
	}
	if len(o.ext) != 0 || len(o.dead) != 1 || o.dead[0] != bt {
		t.Fatalf("the headset's aplay: ext %v dead %v", o.ext, o.dead)
	}
	seen.mu.Lock()
	defer seen.mu.Unlock()
	if last := seen.got[len(seen.got)-1]; last.Noisy != budsID {
		t.Fatalf("%+v", last)
	}
}

// A selftest's Bluetooth stand-in without a microphone is an A2DP
// headset; with one it carries calls.
func TestSimBluetooth(t *testing.T) {
	o, _, _ := newTestOutputs(&nullSink{}, nil)
	o.sim = true
	if err := o.Sim(simArgs{Op: "plug", ID: "bt:a2dp", Kind: route.Bluetooth, Name: "Buds"}); err != nil {
		t.Fatal(err)
	}
	if v := o.View(); v.Media != "bt:a2dp" || v.Call != route.Speaker {
		t.Fatalf("%+v", v)
	}
	if err := o.Sim(simArgs{Op: "plug", ID: "bt:hs", Kind: route.Bluetooth, Name: "Headset", Mic: true}); err != nil {
		t.Fatal(err)
	}
	if v := o.View(); v.Media != "bt:hs" || v.Call != "bt:hs" || v.CallMic != "bt:hs" {
		t.Fatalf("%+v", v)
	}
	// A scan of bluealsa leaves stand-ins alone.
	o.bluetooth(nil, nil)
	if v := o.View(); len(v.Outputs) != 3 {
		t.Fatalf("%+v", v)
	}
}

// testBus is a message bus of the test's own (dbus-daemon), its address;
// SYSTEMD_NSS_DYNAMIC_BYPASS as shell's testBus says.
func testBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	dir := t.TempDir()
	conf, sock := filepath.Join(dir, "bus.conf"), filepath.Join(dir, "bus")
	write(t, conf, `<busconfig>
  <type>session</type>
  <listen>unix:path=`+sock+`</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`)
	cmd := exec.Command(daemon, "--config-file="+conf, "--nofork", "--nopidfile")
	cmd.Env = append(os.Environ(), "SYSTEMD_NSS_DYNAMIC_BYPASS=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return "unix:path=" + sock
}

func busConn(t *testing.T, addr string) *dbus.Conn {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := dbus.Connect(addr)
		if err == nil {
			t.Cleanup(func() { c.Close() })
			return c
		}
		if time.Now().After(end) {
			t.Fatal(err)
		}
	}
}

// fakeBluealsa is bluealsa's manager with the PCMs it has, and BlueZ's
// devices' aliases, on one connection.
type fakeBluealsa struct {
	conn *dbus.Conn
	mu   sync.Mutex
	pcms map[dbus.ObjectPath]map[string]dbus.Variant
}

func (f *fakeBluealsa) GetPCMs() (map[dbus.ObjectPath]map[string]dbus.Variant, *dbus.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[dbus.ObjectPath]map[string]dbus.Variant{}
	for p, props := range f.pcms {
		out[p] = props
	}
	return out, nil
}

func (f *fakeBluealsa) add(t *testing.T, p dbus.ObjectPath, props map[string]dbus.Variant) {
	t.Helper()
	f.mu.Lock()
	f.pcms[p] = props
	f.mu.Unlock()
	if err := f.conn.Emit(bluealsaPath, bluealsaManager+".PCMAdded", p, props); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeBluealsa) remove(t *testing.T, p dbus.ObjectPath) {
	t.Helper()
	f.mu.Lock()
	delete(f.pcms, p)
	f.mu.Unlock()
	if err := f.conn.Emit(bluealsaPath, bluealsaManager+".PCMRemoved", p); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeBluealsa) own(t *testing.T, name string) {
	t.Helper()
	if reply, err := f.conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("%s: %v %v", name, reply, err)
	}
}

type fakeDevice struct{ alias string }

func (d fakeDevice) Get(iface, name string) (dbus.Variant, *dbus.Error) {
	if iface != bluezDevice || name != "Alias" {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", nil)
	}
	return dbus.MakeVariant(d.alias), nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// audiod follows bluealsa on the bus: a headset that connects is plugged
// in by its alias, one that goes is unplugged, all go while bluealsa is
// not running and when the bus connection ends.
func TestFollowBluealsa(t *testing.T) {
	addr := testBus(t)
	f := &fakeBluealsa{conn: busConn(t, addr), pcms: map[dbus.ObjectPath]map[string]dbus.Variant{}}
	if err := f.conn.Export(f, bluealsaPath, bluealsaManager); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.Export(fakeDevice{"Kario Buds"}, budsDev, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	f.own(t, bluezName)
	bus := busConn(t, addr)
	o, _, _ := newTestOutputs(&nullSink{}, nil)
	done := make(chan error, 1)
	go func() { done <- o.followBluealsa(bus) }()
	has := func(id, name string) func() bool {
		return func() bool {
			return slices.ContainsFunc(o.View().Outputs, func(x route.Output) bool { return x.ID == id && x.Name == name && x.MediaOnly })
		}
	}
	none := func() bool { return len(o.View().Outputs) == 1 }

	// bluealsa not running yet: nothing; it starts with a headset.
	time.Sleep(50 * time.Millisecond)
	if !none() {
		t.Fatalf("%+v", o.View())
	}
	f.mu.Lock()
	f.pcms[budsPCM] = pcmProps(budsDev, "A2DP-source", "sink")
	f.mu.Unlock()
	f.own(t, bluealsaName)
	eventually(t, "the headset bluealsa had as it started", has(budsID, "Kario Buds"))

	f.remove(t, budsPCM)
	eventually(t, "the headset gone", none)
	// One BlueZ does not name.
	other := dbus.ObjectPath("/org/bluez/hci0/dev_AA_BB_CC_DD_EE_FF")
	f.add(t, "/org/bluealsa/hci0/dev_AA_BB_CC_DD_EE_FF/a2dpsrc/sink", pcmProps(other, "A2DP-source", "sink"))
	eventually(t, "a headset without a name", has("bt:AA:BB:CC:DD:EE:FF", ""))
	f.add(t, budsPCM, pcmProps(budsDev, "A2DP-source", "sink"))
	eventually(t, "the headset back", has(budsID, "Kario Buds"))
	if v := o.View(); v.Media != budsID || len(v.Outputs) != 3 {
		t.Fatalf("%+v", v)
	}

	if _, err := f.conn.ReleaseName(bluealsaName); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the headsets gone with bluealsa", none)
	f.own(t, bluealsaName)
	eventually(t, "the headsets back with bluealsa", has(budsID, "Kario Buds"))

	bus.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still following a closed connection")
	}
	if !none() {
		t.Fatalf("headsets kept without a bus: %+v", o.View())
	}
}

// fakePCM is a headset's PCM in bluealsa with --a2dp-volume: a volume
// set on it is reported at once, then reaches the headset, which answers
// with the nearest of its own 16 steps; the headset's buttons change it.
type fakePCM struct {
	conn *dbus.Conn
	mu   sync.Mutex
	sets []int
}

func (p *fakePCM) Set(iface, name string, v dbus.Variant) *dbus.Error {
	q, ok := v.Value().(uint16)
	if iface != bluealsaPCM || name != "Volume" || !ok {
		return dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", nil)
	}
	step := btStep(q)
	p.mu.Lock()
	p.sets = append(p.sets, step)
	p.mu.Unlock()
	p.changed(step)
	time.AfterFunc(20*time.Millisecond, func() { p.changed(step &^ 7) })
	return nil
}

func (p *fakePCM) changed(step int) {
	_ = p.conn.Emit(budsPCM, "org.freedesktop.DBus.Properties.PropertiesChanged", bluealsaPCM,
		map[string]dbus.Variant{"Volume": dbus.MakeVariant(uint16(step<<8 | step))}, []string{})
}

func (p *fakePCM) setsNow() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.sets)
}

// A headset with AVRCP's absolute volume keeps media's volume on its
// output: the mixer sets it until the headset says it has a volume of
// its own, which then gets the output's; the user's changes reach the
// headset, its buttons' come back as the output's volume for the Shell
// to keep and show, and none goes round again: the headset's answers to
// a volume audiod set (rounded to its steps) are not its buttons'.
func TestBluetoothHeadsetVolume(t *testing.T) {
	was := btEcho
	btEcho = 300 * time.Millisecond
	t.Cleanup(func() { btEcho = was })
	addr := testBus(t)
	f := &fakeBluealsa{conn: busConn(t, addr), pcms: map[dbus.ObjectPath]map[string]dbus.Variant{}}
	p := &fakePCM{conn: f.conn}
	if err := f.conn.Export(f, bluealsaPath, bluealsaManager); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.Export(fakeDevice{"Kario Buds"}, budsDev, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	if err := f.conn.Export(p, budsPCM, "org.freedesktop.DBus.Properties"); err != nil {
		t.Fatal(err)
	}
	props := pcmProps(budsDev, "A2DP-source", "sink")
	props["Volume"], props["SoftVolume"] = dbus.MakeVariant(uint16(btVolumeMax<<8|btVolumeMax)), dbus.MakeVariant(false)
	f.pcms[budsPCM] = props
	f.own(t, bluezName)
	f.own(t, bluealsaName)

	o, m, _ := newTestOutputs(&nullSink{}, nil)
	var seen views
	o.changed = seen.add
	headset := func() []headsetVolume {
		seen.mu.Lock()
		defer seen.mu.Unlock()
		var out []headsetVolume
		for _, v := range seen.got {
			if v.HeadsetVolume != nil {
				out = append(out, *v.HeadsetVolume)
			}
		}
		return out
	}
	o.SetVolume(budsID, 0.4)
	bus := busConn(t, addr)
	done := make(chan struct{})
	go func() { _ = o.followBluealsa(bus); close(done) }()
	t.Cleanup(func() { bus.Close(); <-done })
	eventually(t, "the headset", func() bool { return o.View().Media == budsID })
	settle := func() { time.Sleep(btEcho + 100*time.Millisecond) }

	// Not a word from the headset yet: the mixer's volume.
	settle()
	if v := o.View(); m.Volume(audio.Media) != 0.4 || v.Absolute || len(p.setsNow()) != 0 {
		t.Fatalf("mixer %v, %+v, set %v", m.Volume(audio.Media), v, p.setsNow())
	}

	// It says its volume: the output's goes there, and the mixer leaves
	// it once it has it.
	p.changed(100)
	eventually(t, "the output's volume on the headset", func() bool { return slices.Equal(p.setsNow(), []int{51}) })
	eventually(t, "the mixer at full scale", func() bool { return m.Volume(audio.Media) == 1 })
	settle()
	if v := o.View(); !v.Absolute || v.Volume != 0.4 || len(headset()) != 0 || len(p.setsNow()) != 1 {
		t.Fatalf("%+v, headset %v, set %v", v, headset(), p.setsNow())
	}

	// The user's change reaches it.
	o.SetVolume(budsID, 0.6)
	eventually(t, "the user's volume on the headset", func() bool { return slices.Equal(p.setsNow(), []int{51, 76}) })
	settle()
	if v := o.View(); v.Volume != 0.6 || m.Volume(audio.Media) != 1 || len(headset()) != 0 || len(p.setsNow()) != 2 {
		t.Fatalf("%+v, headset %v, set %v", v, headset(), p.setsNow())
	}

	// Its buttons: the output's volume, told, not set back.
	p.changed(88)
	want := []headsetVolume{{Output: budsID, Level: 88.0 / btVolumeMax}}
	eventually(t, "the headset's volume told", func() bool { return slices.Equal(headset(), want) })
	settle()
	if v := o.View(); v.Volume != 88.0/btVolumeMax || m.Volume(audio.Media) != 1 || len(p.setsNow()) != 2 || !slices.Equal(headset(), want) {
		t.Fatalf("%+v, headset %v, set %v", v, headset(), p.setsNow())
	}
	o.SetVolume(budsID, 88.0/btVolumeMax)
	o.SetVolume(budsID, 0.2)
	eventually(t, "the next change on the headset", func() bool { return slices.Equal(p.setsNow(), []int{51, 76, 25}) })
	settle()
	if len(p.setsNow()) != 3 || !slices.Equal(headset(), want) {
		t.Fatalf("headset %v, set %v", headset(), p.setsNow())
	}
	// Another connection's word is not bluealsa's.
	other := busConn(t, addr)
	_ = other.Emit(budsPCM, "org.freedesktop.DBus.Properties.PropertiesChanged", bluealsaPCM,
		map[string]dbus.Variant{"Volume": dbus.MakeVariant(uint16(127<<8 | 127))}, []string{})
	settle()
	if v := o.View(); v.Volume != 0.2 || !slices.Equal(headset(), want) {
		t.Fatalf("%+v, headset %v", v, headset())
	}
}
