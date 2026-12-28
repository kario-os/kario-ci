package shell

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// lateAudiod is phone-audiod as far as the volumes and the channels go,
// busy for a moment with one of them (an amixer run, a stream opening):
// it answers that one late and sets it only then, the others at once,
// each request on a goroutine of its own as wire.Serve runs them. late:
// that one ("ring = 0.8"); set: the levels of each category (and output)
// and of the balance, in the order audiod set them.
type lateAudiod struct {
	mu   sync.Mutex
	late string
	set  map[string][]string
}

func (f *lateAudiod) handle(method string, params json.RawMessage) (any, error) {
	var a struct {
		Category, Output string
		Level, Balance   float64
	}
	if err := json.Unmarshal(params, &a); err != nil {
		return nil, err
	}
	key, level := a.Category, a.Level
	switch {
	case method == svc.AudioChannels:
		key, level = "balance", a.Balance
	case method != svc.AudioVolume:
		return nil, errors.New("not in this test")
	case a.Output != "":
		key += " " + a.Output
	}
	l := fmt.Sprint(level)
	f.mu.Lock()
	late := f.late == key+" = "+l
	if late {
		f.late = ""
	}
	f.mu.Unlock()
	if late {
		time.Sleep(300 * time.Millisecond)
	}
	f.mu.Lock()
	f.set[key] = append(f.set[key], l)
	f.mu.Unlock()
	return map[string]bool{"ok": true}, nil
}

// levels waits for audiod to have set key n times and returns the levels.
func (f *lateAudiod) levels(t *testing.T, key string, n int) []string {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got := slices.Clone(f.set[key])
		f.mu.Unlock()
		if len(got) >= n {
			return got
		}
		if time.Now().After(end) {
			t.Fatalf("audiod set %s to %q, want %d levels", key, got, n)
		}
	}
}

// Key repeat, or a key held on a slider in Settings, sets a volume several
// times in a moment, and audiod answers each request on a goroutine of its
// own: late with the first, it must still end at the last level, the one
// the toast shows. The Shell sends the next only once audiod has answered
// the one before, on one queue for the media, ring, notification and call
// volumes and the balance, so audiod coming up (applyVolumes) as a key is
// pressed does not take the key's level back either. Before, each media
// volume, each applyVolumes and each balance went from a goroutine of its
// own, and the late first one was set last.
func TestVolumesInOrder(t *testing.T) {
	speaker := route.Output{ID: route.Speaker, Kind: route.Speaker, Key: route.Speaker}
	dac := route.Output{ID: "usb:1", Kind: route.USB, Name: "KA3", HWVolume: true, Key: "usb:2972:0047"}
	playing := func(c *Core) {
		c.streams = map[string]audio.Stream{"a1": {ID: "a1", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}}
	}
	set := func(t *testing.T, c *Core, key string, vs ...float64) {
		for _, v := range vs {
			if err := c.settingsSet(key, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name string
		do   func(*testing.T, *Core)
		// key: what audiod sets; want: the levels it gets, the first
		// answered late.
		key   string
		want  []string
		toast string
	}{
		{"media volume keys", func(_ *testing.T, c *Core) { playing(c); pressVolume(c, false, 3) },
			audio.Media, []string{"0.6", "0.5", "0.4"}, fmt.Sprintf(tr.T("Media volume %d%%"), 40)},
		{"media volume keys on a USB DAC", func(_ *testing.T, c *Core) {
			c.audioOutputs(outputsOf(dac.ID, "", speaker, dac))
			playing(c)
			pressVolume(c, false, 3)
		}, audio.Media + " " + dac.Key, []string{"0.4", "0.3", "0.2"}, fmt.Sprintf(tr.T("Media volume %d%% · %s"), 20, "KA3")},
		{"audiod coming up as a key is pressed", func(_ *testing.T, c *Core) { playing(c); c.applyVolumes(); c.volumeKey(false) },
			audio.Media, []string{"0.7", "0.6"}, fmt.Sprintf(tr.T("Media volume %d%%"), 60)},
		{"ring volume keys", func(_ *testing.T, c *Core) { pressVolume(c, false, 3) },
			audio.Ring, []string{"0.8", "0.7", "0.6"}, fmt.Sprintf(tr.T("Ring volume %d%%"), 60)},
		{"the notification volume in Settings", func(t *testing.T, c *Core) { set(t, c, ui.SettingNotifyVolume, 0.5, 0.4, 0.3) },
			audio.Notify, []string{"0.5", "0.4", "0.3"}, ""},
		{"speech volume keys while the reader speaks", func(_ *testing.T, c *Core) {
			c.streams = map[string]audio.Stream{"a1": {ID: "a1", App: "system", Name: "speech", Category: audio.Speech, State: ui.PlayPlaying}}
			pressVolume(c, false, 3)
		}, audio.Speech, []string{"0.6", "0.5", "0.4"}, fmt.Sprintf(tr.T("Speech volume %d%%"), 40)},
		{"the speech volume in Settings", func(t *testing.T, c *Core) { set(t, c, ui.SettingSpeechVolume, 0.5, 0.1, 0.3) },
			audio.Speech, []string{"0.5", "0.2", "0.3"}, ""},
		{"the balance in Settings", func(t *testing.T, c *Core) { set(t, c, ui.SettingAudioBalance, -0.1, -0.2, -0.3) },
			"balance", []string{"-0.1", "-0.2", "-0.3"}, ""},
		{"call volume keys", func(_ *testing.T, c *Core) {
			c.audioOutputs(callOutputs(route.Earpiece, []string{route.Earpiece}, speakerOut, earpieceOut))
			c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
			pressVolume(c, false, 3)
		}, audio.Call + " " + route.Earpiece, []string{"0.7", "0.6", "0.5"}, fmt.Sprintf(tr.T("Call volume %d%%"), 50)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := menuCore(t)
			c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
			f := &lateAudiod{late: tc.key + " = " + tc.want[0], set: map[string][]string{}}
			go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), f.handle)
			waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
			tc.do(t, c)
			if tc.toast != "" && (c.toast == nil || c.toast.body != tc.toast) {
				t.Fatalf("toast %+v, want %q", c.toast, tc.toast)
			}
			if got := f.levels(t, tc.key, len(tc.want)); !slices.Equal(got, tc.want) {
				t.Fatalf("audiod set %s to %q, so it holds %s; want %q", tc.key, got, got[len(got)-1], tc.want)
			}
		})
	}
}

// While the speech service's voice plays (the screen reader, a reading
// aloud), and for a second after it last did, the volume keys set the
// speech volume, before media's playing under it: kept, named in the
// toast, never below ui.MinSpeechVolume. With the voice a second gone
// they set media's again; in a call, the call's. Vibrate and silent mode
// leave the voice alone: the reader still speaks, audiod keeps its level.
func TestSpeechVolumeKeys(t *testing.T) {
	c := menuCore(t)
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	f := &lateAudiod{set: map[string][]string{}}
	said := make(chan string, 8)
	sock := filepath.Join(c.cfg.RunDir, svc.AudiodSock)
	go wire.Serve(sock, func(method string, params json.RawMessage) (any, error) {
		if method != svc.SpeechSay {
			return f.handle(method, params)
		}
		var a struct{ Text string }
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		said <- a.Text
		return map[string]any{}, nil
	})
	waitSock(t, sock)
	shown := func() string {
		if c.toast == nil {
			return ""
		}
		return c.toast.body
	}
	music := audio.Stream{ID: "a1", App: "com.phone.music", Category: audio.Media, State: ui.PlayPlaying}
	voice := audio.Stream{ID: "a2", App: "system", Name: "speech", Category: audio.Speech, State: ui.PlayPlaying}
	c.audioStream(music)
	c.audioStream(voice)
	pressVolume(c, false, 6)
	if c.settings.SpeechVolume != ui.MinSpeechVolume || shown() != fmt.Sprintf(tr.T("Speech volume %d%%"), 20) {
		t.Fatalf("six steps down while it speaks: %v, toast %q", c.settings.SpeechVolume, shown())
	}
	if got := f.levels(t, audio.Speech, 6); !slices.Equal(got, []string{"0.6", "0.5", "0.4", "0.3", "0.2", "0.2"}) {
		t.Fatalf("audiod set the voice to %q", got)
	}
	var kept sysSettings
	if raw, err := os.ReadFile(c.settingsPath()); err != nil || json.Unmarshal(raw, &kept) != nil || kept.SpeechVolume != ui.MinSpeechVolume {
		t.Fatalf("kept %v: %v", kept.SpeechVolume, err)
	}
	if d := defaultSettings(); c.settings.MediaVolume != d.MediaVolume || c.settings.RingVolume != d.RingVolume {
		t.Fatalf("media %v, ring %v", c.settings.MediaVolume, c.settings.RingVolume)
	}

	voice.State = ui.PlayEnded
	c.audioStream(voice)
	c.volumeKey(true)
	if c.settings.SpeechVolume != 0.3 || shown() != fmt.Sprintf(tr.T("Speech volume %d%%"), 30) {
		t.Fatalf("as the voice ends: %v, toast %q", c.settings.SpeechVolume, shown())
	}
	c.a11y.spoke = time.Now().Add(-time.Second)
	c.volumeKey(true)
	if c.settings.SpeechVolume != 0.3 || shown() != fmt.Sprintf(tr.T("Media volume %d%%"), 80) {
		t.Fatalf("a second after: %v, toast %q", c.settings.SpeechVolume, shown())
	}

	c.settings.A11y.Reader = true
	for _, mode := range []string{ui.SoundVibrate, ui.SoundSilent} {
		c.soundSwitch.pos = mode
		if c.silentSound(audio.Speech) {
			t.Errorf("%s holds the voice back", mode)
		}
		c.speak("Wi-Fi", true)
		select {
		case got := <-said:
			if got != "Wi-Fi" {
				t.Errorf("%s: said %q", mode, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the reader said nothing", mode)
		}
	}
	c.applyVolumes()
	if got := f.levels(t, audio.Speech, 8); got[7] != "0.3" {
		t.Fatalf("in silent mode audiod set the voice to %q", got)
	}

	c.audioStream(audio.Stream{ID: "a3", App: "system", Name: "speech", Category: audio.Speech, State: ui.PlayPlaying})
	c.audioOutputs(callOutputs(route.Earpiece, []string{route.Earpiece}, speakerOut, earpieceOut))
	c.cellCall(ui.TelCall{ID: "1", Dir: "out", Number: "10086", State: "active"})
	c.volumeKey(false)
	if c.settings.SpeechVolume != 0.3 || shown() != fmt.Sprintf(tr.T("Call volume %d%%"), 70) {
		t.Fatalf("in a call: %v, toast %q", c.settings.SpeechVolume, shown())
	}
}

// settings.set takes the speech volume from 0 to 1, one below
// ui.MinSpeechVolume as that. A settings file from before it (the voice
// played at the notification volume then) gets the default, not the
// notification volume; one below the floor, the floor.
func TestSpeechVolumeSetting(t *testing.T) {
	c := menuCore(t)
	for _, tc := range []struct {
		v, want float64
		err     bool
	}{{0.5, 0.5, false}, {0, ui.MinSpeechVolume, false}, {0.1, ui.MinSpeechVolume, false}, {1, 1, false}, {-0.1, 1, true}, {1.5, 1, true}} {
		if err := c.settingsSet(ui.SettingSpeechVolume, tc.v); (err != nil) != tc.err || c.settings.SpeechVolume != tc.want {
			t.Errorf("settings.set %v: %v, the volume %v", tc.v, err, c.settings.SpeechVolume)
		}
	}
	for _, tc := range []struct {
		file string
		want float64
	}{
		{`{"ring_volume": 0.5, "notify_volume": 0.1}`, 0.7},
		{`{"notify_volume": 0.1, "speech_volume": 0.4}`, 0.4},
		{`{"speech_volume": 0}`, ui.MinSpeechVolume},
	} {
		if err := os.WriteFile(c.settingsPath(), []byte(tc.file), 0o600); err != nil {
			t.Fatal(err)
		}
		c.loadSettings()
		if c.settings.SpeechVolume != tc.want {
			t.Errorf("%s: the speech volume %v, want %v", tc.file, c.settings.SpeechVolume, tc.want)
		}
	}
}
