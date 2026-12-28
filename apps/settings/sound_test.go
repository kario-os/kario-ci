package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The speech volume has a row on the sound page, after the notification
// sounds' and with a bar of its own, and the same row under the screen
// reader's heading; ← and → on either step it by a tenth, never below
// ui.MinSpeechVolume.
func TestSpeechVolumeRow(t *testing.T) {
	p, _, reqs := fakeShell(t)
	pages := make(chan [2]ui.Screen)
	p.a.Post(func() {
		p.s.Settings.NotifyVolume, p.s.Settings.SpeechVolume = 0, 0.3
		a11y, _ := p.groupScreen(a11yGroup)
		pages <- [2]ui.Screen{p.soundScreen(), a11y}
	})
	got := <-pages
	sound, a11y := got[0], got[1]
	i := slices.IndexFunc(sound.Body, func(n ui.Node) bool { return n.ID == ui.SettingSpeechVolume })
	if i < 2 || i+1 >= len(sound.Body) || sound.Body[i-2].ID != ui.SettingNotifyVolume || sound.Body[i+1].Kind != ui.KindProgress || sound.Body[i+1].Fraction != 0.3 {
		t.Fatalf("the sound page: %+v", sound.Body)
	}
	row := sound.Body[i]
	if row.Title != "Speech volume" || row.Trailing != "30%" || row.Subtitle != "The voice of the screen reader and of reading aloud; never below 20%" ||
		len(row.Actions) != 2 || row.Actions[0].ID != "up" || row.Actions[0].Key != "right" || row.Actions[1].ID != "down" || row.Actions[1].Key != "left" {
		t.Fatalf("the row: %+v", row)
	}
	j := slices.IndexFunc(a11y.Body, func(n ui.Node) bool { return n.ID == ui.SettingSpeechVolume })
	if j < 1 || a11y.Body[j-1].ID != ui.SettingReaderOnDemand || !reflect.DeepEqual(a11y.Body[j], row) {
		t.Fatalf("under the screen reader: %+v", a11y.Body)
	}
	for _, c := range []struct {
		screen, action string
		want           float64
	}{{"sound", "down", 0.2}, {"sound", "down", 0.2}, {a11yGroup, "up", 0.3}, {a11yGroup, "down", 0.2}, {a11yGroup, "down", 0.2}, {"sound", "up", 0.3}} {
		p.a.Post(func() { p.action(sdk.ActionEvent{Screen: c.screen, Node: ui.SettingSpeechVolume, Action: c.action}) })
	wait:
		for {
			select {
			case m := <-reqs:
				if m.Cap != ui.CapSettingsSet {
					continue
				}
				var args ui.SettingArgs
				if err := json.Unmarshal(m.Args, &args); err != nil || args.Key != ui.SettingSpeechVolume || args.Value != c.want {
					t.Fatalf("%s on the %s page: sent %s, want %v", c.action, c.screen, m.Args, c.want)
				}
				p.a.Post(func() { p.sets = nil })
				break wait
			case <-time.After(3 * time.Second):
				t.Fatalf("%s on the %s page: nothing sent", c.action, c.screen)
			}
		}
	}
}

// On a phone with a sound switch, Settings › Sound shows the mode it set
// instead of the silent mode switch: OK on the row asks nothing of the
// system, and the page follows the switch when the system says it moved.
// Without one, the switch as before.
func TestSoundModeBySwitch(t *testing.T) {
	others := make(chan ui.Msg, 64)
	p, _, reqs := fakeShellWith(t, others)
	if n := node(p.soundScreen(), ui.SettingSilent); n.Title != "Silent mode" || len(n.Actions) != 1 {
		t.Fatalf("without a switch: %+v", n)
	}
	p.s.Sound.Switch, p.s.Sound.Mode = true, ui.SoundSilent
	s := p.soundScreen()
	if n := node(s, ui.SettingSilent); n.Title != "Sound mode" || n.Trailing != "Silent" || len(n.Actions) != 0 ||
		!strings.Contains(n.Subtitle, "neither ring nor vibrate") || !strings.Contains(texts(s), "Set by the sound switch") {
		t.Fatalf("with one: %+v", s.Body)
	}
	raw, _ := json.Marshal(map[string]string{"key": "sound", "value": ui.SoundVibrate})
	p.a.Post(func() {
		p.a.Push(p.soundScreen())
		p.action(sdk.ActionEvent{Screen: "sound", Node: ui.SettingSilent, Action: "toggle"})
		p.soundChanged(string(raw))
	})
	timeout := time.After(10 * time.Second)
	for {
		select {
		case r := <-reqs:
			t.Fatalf("OK on the row asked the system for %s", r.Cap)
		case m := <-others:
			if m.T != ui.MsgUpdate || m.Screen == nil || m.Screen.ID != "sound" {
				continue
			}
			if n := node(*m.Screen, ui.SettingSilent); n.Trailing != "Vibrate" || !strings.Contains(n.Subtitle, "only vibrate") {
				t.Fatalf("moved to vibrate: %+v", n)
			}
			return
		case <-timeout:
			t.Fatal("the page did not follow the switch")
		}
	}
}
