package shell

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// seqLight reads its values in turn, then the last one from there on.
type seqLight struct{ lux []float64 }

func (s *seqLight) Lux() (float64, error) {
	v := s.lux[0]
	if len(s.lux) > 1 {
		s.lux = s.lux[1:]
	}
	return v, nil
}
func (*seqLight) Name() string { return "seq" }

// A reading past every number (an IIO device whose raw count times its
// scale overflows) or none at all is skipped, logged once: the smoothed
// light stays what the readings around it make, and settings.get still
// answers (one +Inf left the lux NaN for the boot, and settings.get
// refused as unencodable). The script's lux step refuses one.
func TestLightNotANumber(t *testing.T) {
	c := snapCore(t)
	logs := &syncBuffer{}
	c.log.SetOutput(io.MultiWriter(c.log.Writer(), logs))
	settings := &App{M: &Manifest{ID: appSettings, Permissions: []string{ui.PermSystem}}, running: true, ready: true, out: make(chan outbound, 64)}
	c.apps = append(c.apps, settings)
	sim := c.screen.als
	c.screen.als, c.screen.off = &seqLight{lux: []float64{300, math.Inf(1), math.NaN(), math.Inf(-1), 300}}, false
	for range 5 {
		c.senseLight()
	}
	if lux := c.Lux(); !(math.Abs(lux-300) < 0.01) {
		t.Fatalf("300, +Inf, NaN, -Inf, 300 lux smoothed to %v, want 300", lux)
	}
	if n := strings.Count(logs.String(), "light sensor seq: a reading of"); n != 1 {
		t.Errorf("%d log lines for the skipped readings, want 1:\n%s", n, logs.String())
	}
	if want := "light sensor seq: a reading of +Inf lux skipped"; !strings.Contains(logs.String(), want) {
		t.Errorf("no %q in the log:\n%s", want, logs.String())
	}
	var got *ui.Msg
	c.broker.handleFor(settings, ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapSettingsGet}, func(m ui.Msg, _ []*os.File) { got = &m })
	for end := time.After(10 * time.Second); got == nil; {
		select {
		case f := <-c.Events():
			f()
		case <-end:
			t.Fatal("settings.get: no answer")
		}
	}
	var out struct {
		Backlight struct {
			Lux float64 `json:"lux"`
		} `json:"backlight"`
	}
	if !got.OK || json.Unmarshal(got.Data, &out) != nil || out.Backlight.Lux != 300 {
		t.Fatalf("settings.get after a reading past every number: ok %v, err %q, data %.300s", got.OK, got.Err, got.Data)
	}

	c.screen.als = sim
	r := &Runner{C: c, Out: io.Discard}
	if _, ok := sim.(interface{ Set(float64) }); !ok || !c.screen.alsSim {
		return
	}
	if err := r.step("lux", "40"); err != nil {
		t.Fatalf("lux 40: %v", err)
	}
	for _, arg := range []string{"inf", "+Inf", "nan", "-5", "x"} {
		if err := r.step("lux", arg); err == nil {
			t.Errorf("lux %s taken", arg)
		}
	}
	if lux, _ := sim.Lux(); lux != 40 {
		t.Errorf("the simulated sensor reads %v after the refused steps, want 40", lux)
	}
}

func TestAutoLevel(t *testing.T) {
	for _, c := range []struct {
		set  int
		lux  float64
		want int
	}{
		{80, 300, 80}, {80, 0, 24}, {80, 10, 40}, {80, 100, 64}, {80, 50000, 100},
		{10, 0, ui.MinBrightness}, {50, 1000, 65}, {50, 10000, 100},
	} {
		if got := autoLevel(c.set, c.lux); got != c.want {
			t.Errorf("autoLevel(%d, %v) = %d, want %d", c.set, c.lux, got, c.want)
		}
	}
	for lux, prev := 0.0, 0; lux <= 20000; lux += 37 {
		l := autoLevel(80, lux)
		if l < prev {
			t.Fatalf("darker at %v lux (%d) than below it (%d)", lux, l, prev)
		}
		prev = l
	}
}

// Off: the brightness set, whatever the light. On: the light sets the
// level, smoothed, not moved by small changes; daylight turns the keyboard
// light off either way.
func TestAutoBrightness(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var sim bool
	_ = c.onLoop(func() error { sim = c.screen.alsSim; return nil })
	if !sim {
		t.Skip("a real light sensor")
	}
	_ = c.onLoop(func() error {
		settle := func(lux float64) {
			c.SetLux(lux)
			for range 40 {
				c.checkScreen()
			}
		}
		settle(5)
		if b := c.Backlight(); b != defaultBrightness {
			t.Errorf("automatic brightness off: backlight %d%% in the dark", b)
		}
		_ = c.settingsSet(ui.SettingAutoBrightness, 1)
		if b, want := c.Backlight(), autoLevel(defaultBrightness, c.Lux()); b != want {
			t.Errorf("switched on in the dark: %d%%, want %d%% at once", b, want)
		}
		settle(300)
		if b := c.Backlight(); b != defaultBrightness {
			t.Errorf("an ordinary room: %d%%, want the brightness set", b)
		}
		settle(330)
		if b := c.Backlight(); b != defaultBrightness {
			t.Errorf("a little more light moved it to %d%%", b)
		}
		settle(20000)
		if b, k := c.Backlight(), c.KeyLight(); b != 100 || k != -1 {
			t.Errorf("daylight: backlight %d%%, keyboard %d%%", b, k)
		}
		c.SetLux(0)
		c.checkScreen()
		if b := c.Backlight(); b != 100 {
			t.Errorf("one dark reading after daylight dimmed it to %d%%", b)
		}
		_ = c.settingsSet(ui.SettingBrightness, 40)
		settle(300)
		if b, k := c.Backlight(), c.KeyLight(); b != 40 || k != 40 {
			t.Errorf("back indoors at 40%%: backlight %d%%, keyboard %d%%", b, k)
		}
		_ = c.settingsSet(ui.SettingAutoBrightness, 0)
		settle(5)
		if b := c.Backlight(); b != 40 {
			t.Errorf("switched off: %d%%", b)
		}
		return nil
	})
}
