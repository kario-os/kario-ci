package shell

import (
	"encoding/json"
	"errors"
	"fmt"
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
