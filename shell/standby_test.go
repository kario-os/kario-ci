package shell

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/i18n"
)

// What phone-charger draws without the Shell follows the user's settings
// as the Shell's standby screen does, and the board's region without them;
// its data locked screen's calls take the call volumes kept there.
func TestStandbyFollowsTheSettings(t *testing.T) {
	prev := i18n.Lang()
	t.Cleanup(func() { i18n.SetLang(prev) })
	t.Setenv("PHONE_LANG", "")
	at := time.Date(2026, 11, 26, 5, 5, 0, 0, time.UTC)

	dir := t.TempDir()
	settings := `{"language":"es","time_zone":"America/Mexico_City","clock_12h":true,"theme":"retro","brightness":35,"accessibility":{"high_contrast_text":true},` +
		`"call_volumes":{"earpiece":0.4,"speaker":0.6},"ring_volume":0.3,"silent":true}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	s := LoadStandby(dir, SKU{Region: "cn"})
	if s.Lang() != i18n.Spanish || i18n.Lang() != i18n.Spanish {
		t.Errorf("language %q (process %q), want es", s.Lang(), i18n.Lang())
	}
	if got := s.Clock(at); got != "11:05 p. m." {
		t.Errorf("clock %q, want the 12-hour clock in Mexico City", got)
	}
	if got := s.Date(at); got != "miércoles, 25 de noviembre" {
		t.Errorf("date %q, want Mexico City's day in Spanish", got)
	}
	if s.Theme() != "retro" || !s.Contrast() || s.Brightness() != 35 {
		t.Errorf("theme %q contrast %v brightness %d", s.Theme(), s.Contrast(), s.Brightness())
	}
	vols := s.CallVolumes()
	if !maps.Equal(vols, map[string]float64{route.Earpiece: 0.4, route.Speaker: 0.6}) {
		t.Errorf("call volumes %v", vols)
	}
	vols[route.Earpiece] = 1
	if v := s.CallVolumes()[route.Earpiece]; v != 0.4 {
		t.Errorf("the call volumes changed through a copy: the earpiece's %v", v)
	}
	if s.RingVolume() != 0.3 || !s.Silent() {
		t.Errorf("ring volume %v, silent %v", s.RingVolume(), s.Silent())
	}

	none := LoadStandby(t.TempDir(), SKU{Region: "cn"})
	if none.Lang() != i18n.SimplifiedChinese || none.Theme() != "" || none.Contrast() || none.Brightness() != defaultBrightness || none.CallVolumes() != nil ||
		none.RingVolume() != defaultSettings().RingVolume || none.Silent() {
		t.Errorf("no settings: language %q theme %q contrast %v brightness %d call volumes %v ring volume %v silent %v", none.Lang(), none.Theme(),
			none.Contrast(), none.Brightness(), none.CallVolumes(), none.RingVolume(), none.Silent())
	}

	// Where shell/ is encrypted the settings are in it (statefile.Moved).
	moved := t.TempDir()
	if err := os.MkdirAll(filepath.Join(moved, "shell"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(moved, "shell", "settings.json"), []byte(`{"language":"en","call_volumes":{"wired":0.3}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadStandby(moved, SKU{Region: "cn"}).CallVolumes(); !maps.Equal(got, map[string]float64{route.Wired: 0.3}) {
		t.Errorf("shell/settings.json: call volumes %v", got)
	}
	if err := os.WriteFile(filepath.Join(moved, "shell", "settings.json"), []byte(`{"ring_volume":0.5,"silent":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if m := LoadStandby(moved, SKU{Region: "cn"}); m.RingVolume() != 0.5 || !m.Silent() {
		t.Errorf("shell/settings.json: ring volume %v, silent %v", m.RingVolume(), m.Silent())
	}
	if got := none.Clock(at); got != "13:05" {
		t.Errorf("no settings: clock %q, want 24-hour China time", got)
	}
}
