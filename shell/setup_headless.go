package shell

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// The setup wizard's selftest step (headless.go): "setup start" shows the
// wizard from its first step as on a new phone, keeping what it may change
// in the run directory, where the case's Shell after a restart finds it;
// "setup off", and the end of a case that left it on (finish), put that
// back and end the wizard.

// setupKept is what the wizard may change, as the case found it. Large
// text is not in it: the elderly day's cases go on with the size their
// first case chose in the wizard, and a case that only tries a size puts
// it back itself.
type setupKept struct {
	Setup              json.RawMessage `json:"setup,omitempty"`
	Language           string          `json:"language,omitempty"`
	ManualTime         bool            `json:"manual_time,omitempty"`
	Clock12            bool            `json:"clock12,omitempty"`
	LocationOff        bool            `json:"location_off,omitempty"`
	LocationNetworkOff bool            `json:"location_network_off,omitempty"`
	AutoSystemUpdate   bool            `json:"auto_system_update,omitempty"`
	AutoBrightness     bool            `json:"auto_brightness,omitempty"`
}

func (r *Runner) setupKeptPath() string { return filepath.Join(r.C.cfg.RunDir, "selftest-setup.json") }

func (r *Runner) setupStep(arg string) error {
	c := r.C
	switch strings.TrimSpace(arg) {
	case "start":
		if _, err := os.Stat(r.setupKeptPath()); err == nil {
			return errors.New("setup is on already")
		}
		s := c.settings
		k := setupKept{Language: s.Language, ManualTime: s.ManualTime, Clock12: s.Clock12, LocationOff: s.LocationOff,
			LocationNetworkOff: s.LocationNetworkOff, AutoSystemUpdate: s.AutoSystemUpdate, AutoBrightness: s.AutoBrightness}
		if raw, err := os.ReadFile(c.setupPath()); err == nil && json.Valid(raw) {
			k.Setup = raw
		}
		raw, _ := json.Marshal(k)
		if err := statefile.Write(r.setupKeptPath(), raw, 0o600); err != nil {
			return err
		}
		c.setupBegin()
	case "off":
		r.setupEnd()
	default:
		return errors.New("usage: setup start | off")
	}
	return nil
}

// setupEnd puts back what a case's wizard changed.
func (r *Runner) setupEnd() {
	c := r.C
	raw, err := os.ReadFile(r.setupKeptPath())
	if err != nil {
		return
	}
	_ = os.Remove(r.setupKeptPath())
	var k setupKept
	if err := json.Unmarshal(raw, &k); err != nil {
		c.log.Printf("selftest: setup: %s: %v", r.setupKeptPath(), err)
		return
	}
	if len(k.Setup) > 0 {
		_ = statefile.Write(c.setupPath(), k.Setup, 0o600)
	} else {
		_ = os.Remove(c.setupPath())
	}
	c.setup = setupState{}
	if json.Unmarshal(k.Setup, &c.setup.file) != nil {
		c.setup.file = setupFile{}
	}
	s := &c.settings
	s.Language, s.ManualTime, s.Clock12, s.AutoSystemUpdate, s.AutoBrightness = k.Language, k.ManualTime, k.Clock12, k.AutoSystemUpdate,
		k.AutoBrightness
	on := 1.0
	if k.LocationOff {
		on = 0
	}
	_, _ = c.locationSetting(ui.SettingArgs{Key: ui.SettingLocation, Value: on})
	if c.loc.net.loc != nil {
		_ = c.locSetNetwork(!k.LocationNetworkOff)
	}
	s.LocationNetworkOff = k.LocationNetworkOff
	c.applyTimeSync()
	c.applyLocale()
	c.resetAutoLevel()
	c.applyBrightness()
	c.saveSettings()
	c.GoHome()
	c.log.Printf("selftest: setup ended, the settings it changed put back")
}
