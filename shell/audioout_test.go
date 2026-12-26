package shell

import (
	"fmt"
	"testing"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/ui"
)

func outputsOf(media, noisy string, outs ...route.Output) outputsView {
	return outputsView{Decision: route.Decision{Outputs: outs, Media: media}, Volume: 0.5, Noisy: noisy}
}

// What audiod says of the outputs reaches the user: a device that takes
// media says so, media's volume is the device's own and kept for it,
// pulling out the device media played on says media paused, and the
// picker lists the outputs once there is more than the speaker.
func TestAudioOutputs(t *testing.T) {
	c := menuCore(t)
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	headset := route.Output{ID: route.Wired, Kind: route.Wired, Mic: true, Key: route.Wired}
	dac := route.Output{ID: "usb:1", Kind: route.USB, Name: "KA3", HWVolume: true, Key: "usb:2972:0047"}
	if _, ok := c.outputEntry(); ok {
		t.Fatal("a picker with only the speaker")
	}
	c.audioOutputs(outputsOf(route.Speaker, "", speaker))
	c.audioOutputs(outputsOf(route.Wired, "", speaker, headset))
	if c.toast == nil || c.toast.body != tr.T("Playing on %s", tr.T("Wired headset")) {
		t.Fatalf("toast %+v", c.toast)
	}
	c.audioOutputs(outputsOf("usb:1", "", speaker, headset, dac))
	if c.toast.body != tr.T("Playing on %s", "KA3") {
		t.Fatalf("toast %+v", c.toast)
	}

	c.streams = map[string]audio.Stream{"a1": {ID: "a1", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}}
	c.volumeKey(true)
	if v := c.settings.OutputVolumes[dac.Key]; v != 0.6 || c.settings.MediaVolume != 0.7 {
		t.Fatalf("the DAC's volume %v, the speaker's %v", v, c.settings.MediaVolume)
	}
	if c.toast.body != fmt.Sprintf(tr.T("Media volume %d%% · %s"), 60, "KA3") {
		t.Fatalf("toast %+v", c.toast)
	}
	if s := c.settingsGet()["settings"].(sysSettings); s.MediaVolume != 0.6 {
		t.Fatalf("settings.get shows %v", s.MediaVolume)
	}

	c.audioOutputs(outputsOf(route.Wired, "usb:1", speaker, headset))
	if c.toast.body != tr.T("%s disconnected: paused", "KA3") {
		t.Fatalf("toast %+v", c.toast)
	}
	// The headset has no volume of its own yet: audiod's starting level.
	if v := c.mediaVolume(); v != 0.5 {
		t.Fatal(v)
	}
	e, ok := c.outputEntry()
	if !ok || e.label != tr.T("Audio output: %s", tr.T("Wired headset")) {
		t.Fatalf("%+v", e)
	}
	c.openOutputPicker()
	m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
	if !ok || m.title != tr.T("Audio output") || len(m.entries) != 3 {
		t.Fatalf("%+v", c.overlays)
	}
	want := []string{tr.T("%s · in use", tr.T("Automatic: the device connected last")), tr.T("Phone speaker"), tr.T("%s · in use", tr.T("Wired headset"))}
	for i, e := range m.entries {
		if e.label != want[i] {
			t.Errorf("entry %d: %q, want %q", i, e.label, want[i])
		}
	}

	c.audioOutputs(outputsOf(route.Speaker, "", speaker))
	c.volumeKey(false)
	if c.settings.MediaVolume != 0.6 || c.toast.body != fmt.Sprintf(tr.T("Media volume %d%%"), 60) {
		t.Fatalf("the speaker's volume %v, toast %+v", c.settings.MediaVolume, c.toast)
	}
}

// A Bluetooth headset is called by its alias in BlueZ (audiod's Name),
// "Bluetooth audio" where BlueZ has none, in the toasts and the picker;
// going while media plays on it says media paused, as a USB device does.
func TestBluetoothHeadsetOutput(t *testing.T) {
	c := menuCore(t)
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	buds := route.Output{ID: "bt:00:1B:66:A1:B2:C3", Kind: route.Bluetooth, Name: "Kario Buds", MediaOnly: true, Key: "bt:00:1B:66:A1:B2:C3"}
	c.audioOutputs(outputsOf(route.Speaker, "", speaker))
	c.audioOutputs(outputsOf(buds.ID, "", speaker, buds))
	if c.toast == nil || c.toast.body != tr.T("Playing on %s", "Kario Buds") {
		t.Fatalf("toast %+v", c.toast)
	}
	if e, ok := c.outputEntry(); !ok || e.label != tr.T("Audio output: %s", "Kario Buds") {
		t.Fatalf("%+v", e)
	}
	c.openOutputPicker()
	m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
	if !ok || len(m.entries) != 3 || m.entries[2].label != tr.T("%s · in use", "Kario Buds") {
		t.Fatalf("%+v", c.overlays)
	}
	c.audioOutputs(outputsOf(route.Speaker, buds.ID, speaker))
	if c.toast.body != tr.T("%s disconnected: paused", "Kario Buds") {
		t.Fatalf("toast %+v", c.toast)
	}
	buds.Name = ""
	if got := c.outputName(buds); got != tr.T("Bluetooth audio") {
		t.Fatal(got)
	}
}

// A headset's buttons set media's volume on its output (audiod's
// headset_volume): the Shell keeps it for the output and shows it as a
// volume key's would be, and the next volume key goes on from there; an
// event without it leaves the volume as the Shell has it.
func TestHeadsetVolumeFromTheHeadset(t *testing.T) {
	c := menuCore(t)
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	buds := route.Output{ID: "bt:00:1B:66:A1:B2:C3", Kind: route.Bluetooth, Name: "Kario Buds", MediaOnly: true, Key: "bt:00:1B:66:A1:B2:C3"}
	c.settings.OutputVolumes = map[string]float64{buds.Key: 0.4}
	c.audioOutputs(outputsOf(buds.ID, "", speaker, buds))
	level := 88.0 / 127
	v := outputsOf(buds.ID, "", speaker, buds)
	v.Volume, v.HeadsetVolume = level, &headsetVolume{Output: buds.ID, Level: level}
	c.audioOutputs(v)
	if got := c.settings.OutputVolumes[buds.Key]; got != level || c.mediaVolume() != level || c.settings.MediaVolume == level {
		t.Fatalf("kept %v, media volume %v", got, c.mediaVolume())
	}
	if want := fmt.Sprintf(tr.T("Media volume %d%% · %s"), 69, "Kario Buds"); c.toast == nil || c.toast.body != want {
		t.Fatalf("toast %+v, want %q", c.toast, want)
	}
	c.streams = map[string]audio.Stream{"a1": {ID: "a1", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}}
	c.volumeKey(true)
	if got := c.settings.OutputVolumes[buds.Key]; got != 0.8 {
		t.Fatalf("a volume key after the headset's: %v", got)
	}
	c.audioOutputs(outputsOf(buds.ID, "", speaker, buds))
	if got := c.settings.OutputVolumes[buds.Key]; got != 0.8 {
		t.Fatalf("an event without the headset's volume: %v", got)
	}
}
