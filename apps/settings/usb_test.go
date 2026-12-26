package main

import (
	"reflect"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// The USB mode row's actions are network sharing, then file transfer,
// each "usb:" and the mode, the one in force checked (network sharing for
// any mode but MTP), none primary or with a key; the row's end names it.
func TestUSBModeActions(t *testing.T) {
	i18ntest.SetLang(t, "en")
	for mode, in := range map[string]int{"": 0, ui.USBModeNetwork: 0, ui.USBModeMTP: 1, "other": 0} {
		var p app
		p.s.USB.Mode = mode
		want := []ui.Action{{ID: "usb:network", Label: "Network sharing"}, {ID: "usb:mtp", Label: "File transfer (MTP)"}}
		want[in].Checked = true
		if got := node(p.usbScreen(), ui.SettingUSBMode); !reflect.DeepEqual(got.Actions, want) || got.Trailing != want[in].Label {
			t.Errorf("mode %q: %+v", mode, got)
		}
		if got := p.usbItem().Subtitle; got != want[in].Label {
			t.Errorf("mode %q: Settings' row says %q", mode, got)
		}
	}
}
