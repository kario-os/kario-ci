// Package boardprobe is a board's bring-up probe, phone-boardprobe
// (46-qcm6490-checklist.md §1.5): it reads what the SKU's board file says
// the board has (the plan tools/sku.py writes, boardprobe.json) and looks
// for each part in the running device tree and sysfs, answering PASS,
// FAIL, MISSING or SKIP for each with the evidence it read.
package boardprobe

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

// PlanFile is the SKU's plan in a development image (phone-sku-boardprobe).
const PlanFile = "/usr/share/phone/boardprobe.json"

// Plan is tools/sku.py's boardprobe_json.
type Plan struct {
	SKU   string `json:"sku"`
	Board string `json:"board"`
	Name  string `json:"name"`
	// Modem is telephonyd's backend: sim, modemmanager or android-radio.
	Modem   string `json:"modem"`
	Virtual bool   `json:"virtual,omitempty"`
	// Compatible is a whole phone's root compatible; a module board's tree
	// is its carrier's, with the SKU's overlay (DTB, Overlay's labels).
	Compatible string   `json:"compatible,omitempty"`
	DTB        string   `json:"dtb,omitempty"`
	Overlay    []string `json:"overlay,omitempty"`
	Parts      []Part   `json:"parts"`
	Keypad     *Keypad  `json:"keypad,omitempty"`
	// Keys are pressed once each in the keys mode.
	Keys []Key `json:"keys,omitempty"`
	// Buttons and Switches are input devices by name; Switches' keys are
	// lid and sound.
	Buttons     []string          `json:"buttons,omitempty"`
	Switches    map[string]string `json:"switches,omitempty"`
	Display     *Display          `json:"display,omitempty"`
	Outer       *Display          `json:"outer,omitempty"`
	Backlight   string            `json:"backlight,omitempty"`
	LightSensor string            `json:"light_sensor,omitempty"`
	// LEDs are LED class devices by role: notify, torch, keyboard.
	LEDs     map[string]string `json:"leds,omitempty"`
	Firmware *Firmware         `json:"firmware,omitempty"`
	Audio    *Audio            `json:"audio,omitempty"`
	USB      USB               `json:"usb"`
	RTC      RTC               `json:"rtc"`
	Watchdog *Watchdog         `json:"watchdog,omitempty"`
	// NFC is phone-nfcd's controller (nci:/dev/<node>, netlink, sim),
	// NFCESE its eSE (spi:/dev/<node>).
	NFC     string `json:"nfc,omitempty"`
	NFCESE  string `json:"nfc_ese,omitempty"`
	Suspend bool   `json:"suspend,omitempty"`
	// Unverified are the board file's values no board has confirmed yet.
	Unverified []string `json:"unverified,omitempty"`
}

// Part is a [[part]] of the board file.
type Part struct {
	Kind       []string          `json:"kind"`
	Name       string            `json:"name"`
	Bus        string            `json:"bus"`
	Compatible string            `json:"compatible,omitempty"`
	On         map[string]string `json:"on,omitempty"`
	Address    int               `json:"address,omitempty"`
	Facing     string            `json:"facing,omitempty"`
	// Drivers are its mainline drivers' sources; none: no mainline driver.
	Drivers []string `json:"drivers"`
}

// Keypad is the keypad chip on the board's I2C bus (a module board's) or
// a whole phone's own keymap (Chip builtin, no bus).
type Keypad struct {
	Chip       string `json:"chip"`
	Compatible string `json:"compatible,omitempty"`
	Bus        string `json:"bus,omitempty"`
	Address    int    `json:"address,omitempty"`
	Codes      []int  `json:"codes"`
}

// Key is a key by its name in sku/keys.toml and its input event code;
// Shift: typed with shift held (a PC keyboard's #, keys.toml's [pc]).
type Key struct {
	Key   string `json:"key"`
	Code  int    `json:"code"`
	Shift bool   `json:"shift,omitempty"`
}

func (k Key) String() string {
	if k.Shift {
		return fmt.Sprintf("%s (shift+%d)", k.Key, k.Code)
	}
	return fmt.Sprintf("%s (%d)", k.Key, k.Code)
}

// Display is a panel: its compatibles, its pixels, the touchscreen's
// compatible; an outer display's DRM driver.
type Display struct {
	Width       int      `json:"width"`
	Height      int      `json:"height"`
	Compatible  []string `json:"compatible,omitempty"`
	Touchscreen string   `json:"touchscreen,omitempty"`
	DRMDriver   string   `json:"drm_driver,omitempty"`
}

// Firmware is where the coprocessors' firmware is under /lib/firmware,
// and each one's file by its node's label.
type Firmware struct {
	Dir   string            `json:"dir"`
	Files map[string]string `json:"files"`
}

// Audio is the board's sound card: its UCM card (hw:N), its PCMs as
// phone-audiod opens them, the mixer controls the board file names and its
// UCM profile sets.
type Audio struct {
	Card     string   `json:"card,omitempty"`
	Verb     string   `json:"verb,omitempty"`
	PCMs     []string `json:"pcms,omitempty"`
	Controls []string `json:"controls,omitempty"`
}

// USB is the port: whether it can be a host, its device controller's and
// PHY's compatibles ("none": no device controller), its controller's name.
type USB struct {
	Host       bool   `json:"host,omitempty"`
	Device     string `json:"device,omitempty"`
	PHY        string `json:"phy,omitempty"`
	Controller string `json:"controller,omitempty"`
}

// RTC is the board's [rtc] as the probe reads it.
type RTC struct {
	ReadOnly bool `json:"read_only"`
}

// Watchdog is the board's [watchdog]: the longest timeout its driver
// takes, systemd's runtime and pre-timeout.
type Watchdog struct {
	MaxTimeout int    `json:"max_timeout,omitempty"`
	Runtime    string `json:"runtime,omitempty"`
	Pretimeout string `json:"pretimeout,omitempty"`
}

// LoadPlan reads a plan file.
func LoadPlan(path string) (*Plan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePlan(data)
}

// ParsePlan reads a plan.
func ParsePlan(data []byte) (*Plan, error) {
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("plan: %v", err)
	}
	if p.SKU == "" || p.Board == "" {
		return nil, fmt.Errorf("plan: no sku or board")
	}
	return &p, nil
}

func (p *Part) has(kind string) bool { return slices.Contains(p.Kind, kind) }

// i2c is the label of the I2C bus the part is on, "" where the board file
// does not say.
func (p *Part) i2c() string { return p.On["i2c"] }

// onI2C: the part is an I2C client, on its own bus or a camera's CCI.
func (p *Part) onI2C() bool { return p.Bus == "i2c" || p.i2c() != "" }

func (p *Plan) unverified(field string) bool { return slices.Contains(p.Unverified, field) }
