package shell

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// The text status bar with every mark on keeps the clock whole and the
// marks clear of it; words in the middle stay whole beside the marks,
// which give way in their order (the speed, VoLTE, padlock, percentage,
// hotspot, VPN, sound mode) while the input method, the storage running
// out, the location, Wi-Fi, the network and the battery stay; words too
// long for the room left (as beside the storage mark) are cut.
func TestStatusBarGivesWay(t *testing.T) {
	defer i18n.SetLang(i18n.Lang())
	c := snapCore(t)
	c.tel = &telStatus{Registered: true, Signal: 3, RAT: "4G", Radio: true, Data: true, DataState: "connected", IMS: ui.IMSRegistered}
	c.keylock, c.hotspot.on, c.vpn.state, c.settings.NetSpeed = true, true, ui.VPNConnected, true
	c.storage.level = storageFull
	c.soundSwitch.pos = ui.SoundVibrate
	w := newSimWifi()
	if err := w.connect("Kario-Office", ui.WifiArgs{Passphrase: "kario1234"}); err != nil {
		t.Fatal(err)
	}
	c.wifi = w
	c.wifiBarNow()
	bar := func() string {
		c.loc.handed = time.Now()
		can := cv.New(c.cfg.W, 1, stBase)
		c.drawStatus(can)
		return can.Plain()
	}
	// The marks present after the middle are those left once the first
	// in the order gave way.
	order := []string{"K/s", volteMark, "🔒", "%", hotspotMark, "VPN", "📳"}
	inOrder := func(right string) bool {
		gone := 0
		for gone < len(order) && !strings.Contains(right, order[gone]) {
			gone++
		}
		for _, m := range order[gone:] {
			if !strings.Contains(right, m) {
				return false
			}
		}
		return gone > 0
	}
	stay := func(right string) bool {
		pin := "📍"
		if c.storage.level != storageOK {
			pin = storageFullMark + " " + pin
		}
		return strings.Contains(right, pin) && strings.Contains(right, "WiFi█") && strings.Contains(right, "4G ▂▄▆")
	}

	i18n.SetLang(i18n.SimplifiedChinese)
	clock := " " + c.clockText(c.shownNow()) + " "
	if got := bar(); !strings.HasPrefix(got, clock) || !stay(got) || !inOrder(got) {
		t.Fatalf("nothing in the middle: %q", got)
	}
	c.dev.injected = time.Now()
	mid, _ := c.statusMid()
	c.storage.level = storageOK
	got := bar()
	at := strings.Index(got, mid)
	if !strings.HasPrefix(got, clock) || at < 0 || !stay(got[at+len(mid):]) || !inOrder(got[at+len(mid):]) {
		t.Fatalf("%q in the middle: %q", mid, got)
	}
	c.storage.level = storageFull
	got = bar()
	if cut := strings.Index(got, "…"); !strings.HasPrefix(got, clock) || cut < 0 || !strings.HasPrefix(mid, strings.TrimSpace(got[statusMidX:cut])) || !stay(got[cut:]) {
		t.Fatalf("%q in the middle beside the storage mark: %q", mid, got)
	}

	i18n.SetLang(i18n.English)
	mid, _ = c.statusMid()
	got = bar()
	cut := strings.Index(got, "…")
	if !strings.HasPrefix(got, " "+c.clockText(c.shownNow())+" ") || cut < 0 || !strings.HasPrefix(mid, strings.TrimSpace(got[statusMidX:cut])) || !stay(got[cut:]) {
		t.Fatalf("%q in the middle, too long: %q", mid, got)
	}
	if w := cv.StringWidth(got); w > c.cfg.W {
		t.Fatalf("%d columns: %q", w, got)
	}
}

// The text status bar keeps the room of the widest speed: what else shows
// does not change with it.
func TestStatusBarSpeedRoom(t *testing.T) {
	c := snapCore(t)
	c.tel = &telStatus{Registered: true, Signal: 3, RAT: "4G", Radio: true, IMS: ui.IMSRegistered}
	c.keylock, c.hotspot.on, c.settings.NetSpeed = true, true, true
	c.soundSwitch.pos = ui.SoundSilent
	for n := 0; n < c.cfg.W; n++ {
		mid := "● " + strings.Repeat("8", n)
		var bars []string
		for _, bps := range []float64{0, 20 * 1024, 999 * 1024} {
			c.speed.bps = bps
			right, _ := c.statusRight(c.cfg.W, mid)
			bars = append(bars, strings.Join(strings.Fields(strings.Replace(right, formatSpeed(bps), "", 1)), " "))
		}
		if bars[0] != bars[1] || bars[1] != bars[2] {
			t.Fatalf("beside %q the marks change with the speed: %q", mid, bars)
		}
	}
}

// The journal gets the first frame whose status bar shows signal bars,
// once, with the boot's monotonic time: the last stage of the way to
// mobile service, after telephonyd's "to service:" lines (docs/04).
func TestSignalShownOnce(t *testing.T) {
	log := screenLogTo(t)
	c := loopCore(t, t.TempDir())
	dev, _ := DeviceByID("bar-t9")
	mono := func() float64 { return float64(monoMicros(time.Now())) / 1e6 }
	var before, after float64
	_ = c.onLoop(func() error {
		before = mono()
		c.Frame(dev)
		c.tel = &telStatus{Radio: true, Sim: "ready"}
		c.Frame(dev)
		c.tel = &telStatus{Registered: true, RAT: "4G", Radio: true, Sim: "ready"}
		c.Frame(dev)
		if strings.Contains(log.String(), "to service:") {
			t.Errorf("no bars shown yet: %q", log.String())
		}
		c.tel = &telStatus{Registered: true, RAT: "4G", Signal: 3, Radio: true, Sim: "ready"}
		c.Frame(dev)
		c.tel.Signal = 2
		c.Frame(dev)
		c.tel = &telStatus{Radio: true, Sim: "ready"}
		c.Frame(dev)
		c.tel = &telStatus{Registered: true, RAT: "4G", Signal: 4, Radio: true, Sim: "ready"}
		c.Frame(dev)
		after = mono()
		return nil
	})
	m := regexp.MustCompile(`(?m)^phone-shell: to service: signal shown at (\d+\.\d\d) s \(3 of 4 bars, 4G\)$`).FindAllStringSubmatch(log.String(), -1)
	if len(m) != 1 || strings.Count(log.String(), "to service:") != 1 {
		t.Fatalf("want one line for the first bars: %q", log.String())
	}
	if at, _ := strconv.ParseFloat(m[0][1], 64); at < before-0.01 || at > after+0.01 {
		t.Fatalf("shown at %.2f s, not between %.2f and %.2f", at, before, after)
	}
}

// The location's pin is in its out-of-sight state while the parent's
// request was answered in the last locShown, as for an app in the
// background (location_bg_test.go), and not for the foreground app.
func TestStatusLocationBackground(t *testing.T) {
	c := loopCore(t, t.TempDir())
	_ = c.onLoop(func() error {
		c.loc.handed = time.Now()
		if s := c.frameStatus(); !s.Location || s.LocationBg {
			t.Errorf("the foreground app's use: location %v, background %v", s.Location, s.LocationBg)
		}
		c.loc.handed, c.loc.sysHanded = time.Now(), time.Now()
		if s := c.frameStatus(); !s.Location || !s.LocationBg {
			t.Errorf("the parent's request: location %v, background %v", s.Location, s.LocationBg)
		}
		c.loc.handed, c.loc.sysHanded = time.Now().Add(-locShown), time.Now().Add(-locShown)
		if s := c.frameStatus(); s.Location || s.LocationBg {
			t.Errorf("after %s: location %v, background %v", locShown, s.Location, s.LocationBg)
		}
		return nil
	})
}
