package shell

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/kario-os/kario/ui"
)

// switchCore is a Shell from New, on the simulated radios, whose state
// directory is under root: a second one on the same root is the phone
// after a restart.
func switchCore(t *testing.T, root string, logTo *syncBuffer) *Core {
	t.Helper()
	t.Setenv("PHONE_SIM_RADIOS", "1")
	run, err := os.MkdirTemp("", "radioswitch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1}
	if logTo != nil {
		cfg.Log = logTo
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if radioName(c.wifi) != "sim" || radioName(c.bt) != "sim" {
		c.Shutdown()
		t.Skipf("radios %s and %s, not the simulated ones", radioName(c.wifi), radioName(c.bt))
	}
	return c
}

// pumpFor runs c's loop until cond holds or d is over; it tells which.
func pumpFor(c *Core, d time.Duration, cond func() bool) bool {
	end := time.After(d)
	for !cond() {
		select {
		case f := <-c.ev:
			f()
		case <-time.After(5 * time.Millisecond):
		case <-end:
			return cond()
		}
	}
	return true
}

// radioSet is Settings' wifi.set or bt.set of the switch, answered.
func radioSet(t *testing.T, c *Core, capName string, on bool) {
	t.Helper()
	settings := &App{M: &Manifest{ID: appSettings, Name: "Settings", Permissions: []string{ui.PermSystem}}, running: true, ready: true}
	raw, _ := json.Marshal(map[string]bool{"enabled": on})
	var err error
	done := false
	c.broker.dispatchRadios(settings, ui.Msg{T: ui.MsgReq, Cap: capName, Args: raw}, func(_ any, e error) { err, done = e, true })
	if !pumpFor(c, 5*time.Second, func() bool { return done }) || err != nil {
		t.Fatalf("%s %v: done %v, %v", capName, on, done, err)
	}
}

func radiosOn(c *Core) (wifi, bt bool) {
	ws, _ := c.wifi.state()
	bs, _ := c.bt.state()
	return ws.Enabled, bs.Enabled
}

// wt-wifiboot: Wi-Fi the user turned off came back on after a restart, as
// iwd powers its radio up whenever it starts (BlueZ the same); only
// airplane mode's switches were kept. The user's switches hold now.
func TestRadioSwitchesHoldAcrossRestarts(t *testing.T) {
	root := t.TempDir()
	c := switchCore(t, root, nil)
	radioSet(t, c, ui.CapWifiSet, false)
	radioSet(t, c, ui.CapBTSet, false)
	raw, _ := os.ReadFile(filepath.Join(root, "state", "settings.json"))
	if !strings.Contains(string(raw), `"wifi_off": true`) || !strings.Contains(string(raw), `"bt_off": true`) {
		t.Errorf("the switches not saved:\n%s", raw)
	}
	c.Shutdown()

	said := &syncBuffer{}
	c = switchCore(t, root, said)
	lines := []string{"radios: at boot: Wi-Fi off (the user turned it off)\n", "radios: at boot: Bluetooth off (the user turned it off)\n"}
	// Each line is posted to the loop once its radio has switched.
	pumpFor(c, 5*time.Second, func() bool {
		w, b := radiosOn(c)
		return !w && !b && strings.Contains(said.String(), lines[0]) && strings.Contains(said.String(), lines[1])
	})
	if w, b := radiosOn(c); w || b {
		t.Fatalf("after the restart Wi-Fi %v, Bluetooth %v; the user had turned both off", w, b)
	}
	hasAll(t, said.String(), lines...)
	radioSet(t, c, ui.CapWifiSet, true)
	radioSet(t, c, ui.CapBTSet, true)
	c.Shutdown()

	said = &syncBuffer{}
	c = switchCore(t, root, said)
	defer c.Shutdown()
	pumpFor(c, 300*time.Millisecond, func() bool { return false })
	if w, b := radiosOn(c); !w || !b {
		t.Fatalf("after the user turned them on again and a restart: Wi-Fi %v, Bluetooth %v", w, b)
	}
	if strings.Contains(said.String(), "radios: at boot:") {
		t.Errorf("switched at boot with the switches on:\n%s", said.String())
	}
}

// lateRadio is a radio whose device comes at a time, before which it
// cannot be switched; set: what it was switched to.
type lateRadio struct {
	mu  sync.Mutex
	at  time.Time
	set []bool
}

func (r *lateRadio) hasDevice() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !time.Now().Before(r.at)
}

func (r *lateRadio) setEnabled(on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Now().Before(r.at) {
		return errors.New("no device")
	}
	r.set = append(r.set, on)
	return nil
}

func (r *lateRadio) switched() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.set...)
}

// The 6T's Wi-Fi comes some 20 s into the boot, about when the Shell
// starts; iwd powers it up as it comes. The user's switch is applied once
// it is there, as the settings are by then.
func TestRadiosAtBootWaitForTheDevice(t *testing.T) {
	oldWait, oldPoll := radioBootWait, radioBootPoll
	radioBootWait, radioBootPoll = 400*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { radioBootWait, radioBootPoll = oldWait, oldPoll })
	core := func() (*Core, *syncBuffer) {
		c := localeCore(t)
		buf := &syncBuffer{}
		c.log, c.ev = log.New(buf, "", 0), make(chan func(), 64)
		return c, buf
	}
	for _, tc := range []struct {
		name  string
		s     sysSettings
		late  time.Duration
		user  func(c *Core)
		bt    bool
		set   []bool
		said  string
		quiet bool
	}{
		{name: "turned off", s: sysSettings{WifiOff: true}, late: 80 * time.Millisecond, set: []bool{false},
			said: "radios: at boot: Wi-Fi off (the user turned it off)\n"},
		{name: "on", late: 10 * time.Millisecond, quiet: true},
		{name: "turned on before the device came", s: sysSettings{WifiOff: true}, late: 80 * time.Millisecond, quiet: true,
			user: func(c *Core) { c.settings.WifiOff = false }},
		{name: "airplane mode", s: sysSettings{Airplane: true, WifiOff: false}, late: 30 * time.Millisecond, set: []bool{false},
			said: "radios: at boot: Wi-Fi off (airplane mode)\n"},
		{name: "kept on in airplane mode", s: sysSettings{Airplane: true, WifiOff: true, AirplaneWifi: true, KeepWifi: true}, set: []bool{true},
			said: "radios: at boot: Wi-Fi on (airplane mode)\n"},
		{name: "the hotspot", s: sysSettings{Hotspot: true, WifiOff: true}, quiet: true},
		{name: "no device", s: sysSettings{WifiOff: true}, late: time.Hour, said: "radios: at boot: no Wi-Fi device after 400ms; not switched\n"},
		{name: "Bluetooth", bt: true, s: sysSettings{BTOff: true, WifiOff: false}, late: 30 * time.Millisecond, set: []bool{false},
			said: "radios: at boot: Bluetooth off (the user turned it off)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, buf := core()
			c.settings = tc.s
			r := &lateRadio{at: time.Now().Add(tc.late)}
			if tc.bt {
				c.radioAtBoot("Bluetooth", r, &c.btOrder, btBootSwitch)
			} else {
				c.radioAtBoot("Wi-Fi", r, &c.wifiOrder, wifiBootSwitch)
			}
			if tc.user != nil {
				tc.user(c)
			}
			d := radioBootWait + 300*time.Millisecond
			if tc.quiet {
				d = tc.late + 150*time.Millisecond
			}
			pumpFor(c, d, func() bool { return !tc.quiet && strings.Contains(buf.String(), tc.said) })
			if got := r.switched(); len(got) != len(tc.set) || len(got) > 0 && got[0] != tc.set[0] {
				t.Errorf("switched %v, want %v", got, tc.set)
			}
			if got := buf.String(); tc.quiet && got != "" || !tc.quiet && got != tc.said {
				t.Errorf("said %q, want %q", got, tc.said)
			}
		})
	}
}

// The user's switch is kept once the radio has followed it, outside
// airplane mode; airplane mode's end brings back switches that are the
// user's from then on, and Wi-Fi turned on over the hotspot is on.
func TestRadioSwitchesAndAirplaneMode(t *testing.T) {
	w, b := newSimWifi(), &simBT{enabled: true}
	ht := newHotspotTest(t, w)
	c := ht.c
	c.bt = b
	airplane := func(on bool) {
		t.Helper()
		done := false
		c.setAirplane(on, func(err error) { done = err == nil })
		ht.pump("airplane mode", func() bool { return done })
	}
	radioSet(t, c, ui.CapWifiSet, false)
	if !c.settings.WifiOff || c.settings.BTOff {
		t.Fatalf("Wi-Fi off: WifiOff %v, BTOff %v", c.settings.WifiOff, c.settings.BTOff)
	}
	airplane(true)
	radioSet(t, c, ui.CapWifiSet, true)
	if !c.settings.WifiOff {
		t.Fatal("Wi-Fi turned on in airplane mode is the user's switch outside it")
	}
	airplane(false)
	if ws, _ := w.state(); !ws.Enabled || c.settings.WifiOff || c.settings.BTOff {
		t.Fatalf("after airplane mode: Wi-Fi %v, WifiOff %v, BTOff %v", ws.Enabled, c.settings.WifiOff, c.settings.BTOff)
	}

	radioSet(t, c, ui.CapBTSet, false)
	airplane(true)
	airplane(false)
	if bs, _ := b.state(); bs.Enabled || !c.settings.BTOff || c.settings.WifiOff {
		t.Fatalf("Bluetooth off through airplane mode: on %v, BTOff %v, WifiOff %v", bs.Enabled, c.settings.BTOff, c.settings.WifiOff)
	}

	// A switch the radio did not follow is not kept.
	c.bt = &failingBT{simBT: b}
	ht.req(ht.app, ui.CapBTSet, ui.BTArgs{Enabled: on(true)})
	if r := ht.reply(ht.app); r.OK || !c.settings.BTOff {
		t.Fatalf("a failed switch: %+v, BTOff %v", r, c.settings.BTOff)
	}

	radioSet(t, c, ui.CapWifiSet, false)
	if _, err := ht.set(ui.HotspotArgs{Enabled: on(true)}); err != nil {
		t.Fatal(err)
	}
	ht.pump("Wi-Fi's switch recorded", func() bool { return c.settings.HotspotWifiOff })
	ht.req(ht.app, ui.CapWifiSet, ui.WifiArgs{Enabled: on(true)})
	if r := ht.reply(ht.app); !r.OK || c.settings.WifiOff || c.settings.Hotspot {
		t.Fatalf("Wi-Fi on over the hotspot: %+v, WifiOff %v, hotspot %v", r, c.settings.WifiOff, c.settings.Hotspot)
	}
}

type failingBT struct{ *simBT }

func (f *failingBT) setEnabled(bool) error { return errors.New("no adapter") }

// BlueZ powers an adapter up as it comes; the Shell switches it after.
func TestBluezSettled(t *testing.T) {
	const a = dbus.ObjectPath("/org/bluez/hci0")
	for state, want := range map[string]bool{"": true, "on": true, "off": true, "off-blocked": true, "off-enabling": false, "on-disabling": false} {
		props := map[string]dbus.Variant{"Powered": dbus.MakeVariant(state == "on")}
		if state != "" {
			props["PowerState"] = dbus.MakeVariant(state)
		}
		o := bluezObjs{a: {bluezAdapter: props}}
		if got := bluezSettled(o, a); got != want {
			t.Errorf("PowerState %q: settled %v, want %v", state, got, want)
		}
	}
	if bluezSettled(bluezObjs{}, "") {
		t.Error("settled without an adapter")
	}
	if _, r := newFakeIwd(t); !r.hasDevice() {
		t.Error("iwd's station: no device")
	}
}

// shell-log took the runner's trace of its own step, which holds the text
// it waits for, as the Shell's line.
func TestShellLogLine(t *testing.T) {
	const step = "shell: 02:45:37.597836 script 8571: shell-log radios: at boot: Wi-Fi off (the user turned it off)"
	const line = "shell: 02:45:35.101002 radios: at boot: Wi-Fi off (the user turned it off)"
	if got := shellLogLine("shell: 02:45:30.000001 radios: wifi sim, bluetooth sim\n"+step+"\n", "radios: at boot: Wi-Fi off"); got != "" {
		t.Errorf("the step's own trace: %q", got)
	}
	if got := shellLogLine(line+"\n"+step+"\n", "radios: at boot: Wi-Fi off"); got != line {
		t.Errorf("got %q, want %q", got, line)
	}
}

// A case that turns Wi-Fi or Bluetooth off turns it on again before it
// ends: the switches hold across restarts, and the cases after it (in its
// part, or another part in the same Shell) find them on.
func TestSelftestRadioSwitchesRestored(t *testing.T) {
	n := 0
	for _, text := range strings.Split(SelftestScript, "\n== ")[1:] {
		name, body, _ := strings.Cut(text, "\n")
		last := map[string]string{}
		for _, l := range strings.Split(body, "\n") {
			if f := strings.Fields(l); len(f) >= 3 && f[0] == "radio" && (f[1] == "wifi" || f[1] == "bt") {
				last[f[1]] = f[2]
			}
		}
		for radio, state := range last {
			n++
			if state != "on" {
				t.Errorf("%s: leaves %s %s", name, radio, state)
			}
		}
	}
	if n == 0 {
		t.Fatal("no case switches Wi-Fi or Bluetooth")
	}
}
