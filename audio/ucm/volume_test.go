package ucm

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

// profileTool is a fakeTool whose profile has values (alsaucm's get).
type profileTool struct {
	fakeTool
	values map[string]string
	gets   []string
}

func (p *profileTool) Get(id string) (string, error) {
	p.gets = append(p.gets, id)
	if v, ok := p.values[id]; ok {
		return v, nil
	}
	return "", errors.New("alsaucm: error failed to get " + id + ": No such file or directory")
}

// fakeMixer holds the card's controls; ops are what was asked of it.
type fakeMixer struct {
	ctl map[string]Control
	ops []string
}

func (m *fakeMixer) Get(ctl string) (Control, error) {
	m.ops = append(m.ops, "get "+ctl)
	c, ok := m.ctl[ctl]
	if !ok {
		return Control{}, errors.New("amixer: Cannot find the given element from control hw:0")
	}
	return c, nil
}

func (m *fakeMixer) Set(ctl, values string) error {
	m.ops = append(m.ops, "set "+ctl+" "+values)
	c := m.ctl[ctl]
	c.Values = values
	m.ctl[ctl] = c
	return nil
}

func (m *fakeMixer) Value(ctl string) (string, error) {
	c, ok := m.ctl[ctl]
	if !ok {
		return "", errors.New("amixer: Cannot find the given element from control hw:0")
	}
	return c.Values, nil
}

func (m *fakeMixer) expect(t *testing.T, step string, want ...string) {
	t.Helper()
	if !slices.Equal(m.ops, want) {
		t.Fatalf("%s: the mixer got\n  %s\nwant\n  %s", step, strings.Join(m.ops, "\n  "), strings.Join(want, "\n  "))
	}
	m.ops = nil
}

const (
	earCtl = "RX0 Digital Volume"
	spkCtl = "name='Speaker Volume'"
)

// The WCD934x's RX0 digital gain (SOC_SINGLE_S8_TLV, -84 to 40 dB) at
// 0 dB, and a speaker amplifier's 0 to 255 at -50 to 0 dB.
func cardControls() map[string]Control {
	return map[string]Control{
		earCtl: {Min: -84, Max: 40, Count: 1, Values: "0", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true},
		spkCtl: {Min: 0, Max: 255, Count: 2, Values: "200,200", DB: true, MinDB: -5000, MaxDB: 0},
	}
}

// The 6T's earpiece's PlaybackVolume as its profile has it, and one for
// the speaker as a board might name it.
var (
	earValue   = map[string]string{"PlaybackVolume/Earpiece/Voice Call": earCtl}
	bothValues = map[string]string{"PlaybackVolume/Earpiece/Voice Call": earCtl, "PlaybackVolume/Speaker1/Voice Call": spkCtl}
)

// The 6T's set-ups with a profile of these values, started, no call.
func volumePhone(t *testing.T, state string, values map[string]string) (*Router, *profileTool, *fakeMixer) {
	t.Helper()
	p := &profileTool{values: values}
	m := &fakeMixer{ctl: cardControls()}
	r := phone(p, state)
	r.Mixer = m
	must(t, r.Start())
	must(t, r.SetCalls(nil))
	p.runs = nil
	return r, p, m
}

// The call volume is the earpiece's and the speaker's own, set on the
// control the profile names for each only while a call is in its
// set-up; the control has its value back when the call leaves it.
// Before, calls kept the profile's volume.
func TestCallVolume(t *testing.T) {
	r, p, m := volumePhone(t, filepath.Join(t.TempDir(), "audiod-ucm.json"), bothValues)
	if want := []string{"CapturePCM/Mic/Voice Call", "PlaybackVolume/Earpiece/Voice Call", "PlaybackVolume/Speaker1/Voice Call"}; !slices.Equal(slices.Sorted(slices.Values(p.gets)), want) {
		t.Fatalf("asked the profile for %q, want %q", p.gets, want)
	}
	if got := r.CallVolumes(); len(got) != 2 || got[route.Earpiece] != earCtl || got[route.Speaker] != spkCtl {
		t.Fatalf("call volumes %q", got)
	}

	must(t, r.SetCallVolume(route.Earpiece, 0.5))
	must(t, r.SetCallVolume(route.Speaker, 0.3))
	m.expect(t, "no call")

	must(t, r.Call(tel("c1", "dialing", false)))
	m.expect(t, "dialing", "get "+earCtl, "set "+earCtl+" -12")
	must(t, r.Call(tel("c1", "active", false)))
	m.expect(t, "connected")
	must(t, r.SetCallVolume(route.Earpiece, 0.8))
	m.expect(t, "a key", "get "+earCtl, "set "+earCtl+" -5")
	must(t, r.SetCallVolume(route.Speaker, 0.4))
	m.expect(t, "the speaker's, on the earpiece")

	must(t, r.SetRoute(ui.RouteSpeaker))
	m.expect(t, "speaker", "set "+earCtl+" 0", "get "+spkCtl, "set "+spkCtl+" 181,181")
	must(t, r.Call(tel("c1", "active", true)))
	m.expect(t, "mute", "get "+spkCtl)
	must(t, r.SetRoute(ui.RouteEarpiece))
	m.expect(t, "earpiece", "set "+spkCtl+" 200,200", "get "+earCtl, "set "+earCtl+" -5")

	must(t, r.Call(tel("c1", "ended", false)))
	m.expect(t, "ended", "set "+earCtl+" 0")
	must(t, r.SetCallVolume(route.Earpiece, 0.2))
	m.expect(t, "after the call")
	if c := m.ctl[earCtl]; c.Values != "0" {
		t.Fatalf("the earpiece's control left at %s", c.Values)
	}
}

// An output the user has not set a call volume for keeps the profile's
// level; the speaker without a control in the profile too.
func TestCallVolumeUnset(t *testing.T) {
	r, _, m := volumePhone(t, "", earValue)
	if got := r.CallVolumes(); len(got) != 1 || got[route.Earpiece] != earCtl {
		t.Fatalf("call volumes %q", got)
	}
	must(t, r.Call(tel("c1", "active", false)))
	m.expect(t, "not set yet")
	must(t, r.SetCallVolume(route.Speaker, 0.5))
	must(t, r.SetRoute(ui.RouteSpeaker))
	m.expect(t, "a speaker without a control")
	must(t, r.SetCallVolume(route.Earpiece, 0.5))
	m.expect(t, "the earpiece's, on the speaker")
	must(t, r.SetRoute(ui.RouteEarpiece))
	m.expect(t, "earpiece", "get "+earCtl, "set "+earCtl+" -12")
}

// audiod restarting mid-call: the new run gives the control back the
// value it had before the call, which it had only in the state file.
func TestCallVolumeRestart(t *testing.T) {
	state := filepath.Join(t.TempDir(), "audiod-ucm.json")
	r, _, m := volumePhone(t, state, earValue)
	must(t, r.SetCallVolume(route.Earpiece, 0.5))
	must(t, r.Call(tel("c1", "active", false)))
	m.expect(t, "call", "get "+earCtl, "set "+earCtl+" -12")

	r = phone(&profileTool{values: earValue}, state)
	r.Mixer = m
	must(t, r.Start())
	must(t, r.SetCallVolume(route.Earpiece, 0.7))
	m.expect(t, "before telephonyd's list")
	must(t, r.SetCalls([]ui.TelCall{tel("c1", "active", false)}))
	m.expect(t, "the call goes on", "get "+earCtl, "set "+earCtl+" -8")
	must(t, r.Call(tel("c1", "ended", false)))
	m.expect(t, "ended", "set "+earCtl+" 0")
}

func TestControlLevel(t *testing.T) {
	wcd, err := parseControl("numid=37,iface=MIXER,name='RX0 Digital Volume'\n" +
		"  ; type=INTEGER,access=rw---R--,values=1,min=-84,max=40,step=0\n  : values=-6\n" +
		"  | dBscale-min=-84.00dB,step=1.00dB,mute=1\n")
	if err != nil || wcd != (Control{Min: -84, Max: 40, Count: 1, Values: "-6", DB: true, MinDB: -8400, MaxDB: 4000, Mute: true}) {
		t.Fatalf("%+v %v", wcd, err)
	}
	amp, err := parseControl("numid=5,iface=MIXER,name='Speaker Volume'\n" +
		"  ; type=INTEGER,access=rw---R--,values=2,min=0,max=255,step=0\n  : values=200,200\n" +
		"  | dBminmax-min=-50.00dB,max=0.00dB\n")
	if err != nil || amp != (Control{Min: 0, Max: 255, Count: 2, Values: "200,200", DB: true, MinDB: -5000, MaxDB: 0}) {
		t.Fatalf("%+v %v", amp, err)
	}
	plain, err := parseControl("numid=9,iface=MIXER,name='Earpiece Volume'\n" +
		"  ; type=INTEGER,access=rw------,values=1,min=0,max=15,step=0\n  : values=9\n")
	if err != nil || plain.DB {
		t.Fatalf("%+v %v", plain, err)
	}
	for _, out := range []string{
		"numid=3,iface=MIXER,name='SLIM RX0 MUX'\n  ; type=ENUMERATED,access=rw------,values=1,items=9\n  : values=1\n",
		"amixer: Cannot find the given element from control hw:0\n",
	} {
		if _, err := parseControl(out); err == nil {
			t.Errorf("read as a volume: %q", out)
		}
	}
	for _, c := range []struct {
		ctl  Control
		v    float64
		want string
	}{
		{wcd, 1, "0"}, {wcd, 0.8, "-5"}, {wcd, 0.5, "-12"}, {wcd, 0.1, "-22"}, {wcd, 0, "-24"},
		{amp, 1, "255,255"}, {amp, 0.5, "193,193"}, {amp, 0.1, "144,144"},
		// No dB scale: a share of the range, never its minimum.
		{plain, 1, "15"}, {plain, 0.5, "8"}, {plain, 0.01, "1"},
		// Its whole scale above -24 dB: never the minimum, which mutes.
		{Control{Min: 0, Max: 20, Count: 1, DB: true, MinDB: -1000, MaxDB: 1000, Mute: true}, 0.1, "1"},
	} {
		if got := c.ctl.Level(c.v); got != c.want {
			t.Errorf("%+v at %v: %s, want %s", c.ctl, c.v, got, c.want)
		}
	}
}

// The uplink's controls as amixer's cget shows them on the 6T: a mux by
// its item's name, a switch, a gain; a control of two channels has two.
func TestControlValue(t *testing.T) {
	for _, c := range []struct{ out, want string }{
		{"numid=1201,iface=MIXER,name='CDC_IF TX7 MUX'\n  ; type=ENUMERATED,access=rw------,values=1,items=4\n" +
			"  ; Item #0 'ZERO'\n  ; Item #1 'RX_MIX_TX7'\n  ; Item #2 'DEC7'\n  ; Item #3 'DEC7_192'\n  : values=2\n", "DEC7"},
		{"numid=1420,iface=MIXER,name='VoiceMMode1 Capture Mixer SLIMBUS_0_TX'\n  ; type=BOOLEAN,access=rw------,values=1\n  : values=on\n", "on"},
		{"numid=811,iface=MIXER,name='DEC7 Volume'\n  ; type=INTEGER,access=rw---R--,values=1,min=-84,max=40,step=0\n  : values=0\n" +
			"  | dBscale-min=-84.00dB,step=1.00dB,mute=1\n", "0"},
		{"numid=5,iface=MIXER,name='Speaker Volume'\n  ; type=INTEGER,access=rw---R--,values=2,min=0,max=255,step=0\n  : values=200,200\n", "200,200"},
	} {
		if got, err := parseValue(c.out); err != nil || got != c.want {
			t.Errorf("%q: %q %v, want %q", c.out, got, err, c.want)
		}
	}
	if v, err := parseValue("amixer: Cannot find the given element from control hw:0\n"); err == nil {
		t.Errorf("a missing control read as %q", v)
	}
}

// The real amixer and alsaucm get each argument as its own (a control's
// name with spaces, a value below 0 after "--"); alsaucm's get prints
// the value after the id.
func TestAmixerAndValues(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	cget := "numid=37,iface=MIXER,name='RX0 Digital Volume'\n  ; type=INTEGER,access=rw---R--,values=1,min=-84,max=40,step=0\n" +
		"  : values=-6\n  | dBscale-min=-84.00dB,step=1.00dB,mute=1\n"
	amixer := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\"; done >>" + log + "\n" +
		"case \"$*\" in *cget*) printf %s \"" + cget + "\";; esac\n"
	alsaucm := "#!/bin/sh\nfor a in \"$@\"; do printf '[%s]\\n' \"$a\"; done >>" + log + "\n" +
		"case \"$*\" in *Earpiece*) echo ' PlaybackVolume/Earpiece/Voice Call=RX0 Digital Volume';;\n" +
		"*) echo 'alsaucm: error failed to get PlaybackVolume/Speaker1/Voice Call: No such file or directory' >&2; exit 1;; esac\n"
	for name, script := range map[string]string{"amixer": amixer, "alsaucm": alsaucm} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mx := Amixer{Card: "hw:0", Path: filepath.Join(dir, "amixer")}
	c, err := mx.Get("RX0 Digital Volume")
	if err != nil || c.Values != "-6" || !c.Mute {
		t.Fatalf("%+v %v", c, err)
	}
	must(t, mx.Set("RX0 Digital Volume", "-12"))
	must(t, mx.Set("name='Speaker Volume',index=1", "193,193"))
	if v, err := mx.Value("RX0 Digital Volume"); err != nil || v != "-6" {
		t.Fatalf("value %q %v", v, err)
	}
	a := Alsaucm{Card: "hw:0", Path: filepath.Join(dir, "alsaucm")}
	if v, err := a.Get("PlaybackVolume/Earpiece/Voice Call"); err != nil || v != "RX0 Digital Volume" {
		t.Fatalf("%q %v", v, err)
	}
	if v, err := a.Get("PlaybackVolume/Speaker1/Voice Call"); err == nil || !strings.Contains(err.Error(), "No such file or directory") {
		t.Fatalf("a value the profile lacks: %q %v", v, err)
	}
	raw, _ := os.ReadFile(log)
	want := "[-D]\n[hw:0]\n[cget]\n[name='RX0 Digital Volume']\n" +
		"[-q]\n[-D]\n[hw:0]\n[--]\n[cset]\n[name='RX0 Digital Volume']\n[-12]\n" +
		"[-q]\n[-D]\n[hw:0]\n[--]\n[cset]\n[name='Speaker Volume',index=1]\n[193,193]\n" +
		"[-D]\n[hw:0]\n[cget]\n[name='RX0 Digital Volume']\n" +
		"[-c]\n[hw:0]\n[get]\n[PlaybackVolume/Earpiece/Voice Call]\n" +
		"[-c]\n[hw:0]\n[get]\n[PlaybackVolume/Speaker1/Voice Call]\n"
	if string(raw) != want {
		t.Fatalf("args:\n%s\nwant:\n%s", raw, want)
	}
}
