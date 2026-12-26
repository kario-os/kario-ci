package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Sound has a row for the ringtone and one for the notification
// sound; choosing lists the music library's tracks (media.list@2, the demo
// tracks left out) after the phone's tone, and picking a MIDI file sends
// settings.set ringtone with its media ID, the row then naming the track.
// Before 2026-12-21 there was no choice.
func TestRingtonePicker(t *testing.T) {
	others := make(chan ui.Msg, 64)
	p, shell, reqs := fakeShellWith(t, others)
	const midi = "music:Tones/tone.mid"
	answer := func(m ui.Msg, v any) {
		data, _ := json.Marshal(v)
		if err := shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	page := func(id string, ok func(ui.Screen) bool) ui.Screen {
		timeout := time.After(10 * time.Second)
		for {
			select {
			case m := <-others:
				if (m.T == ui.MsgUpdate || m.T == ui.MsgPush) && m.Screen != nil && m.Screen.ID == id && ok(*m.Screen) {
					return *m.Screen
				}
			case <-timeout:
				t.Fatalf("no page %s as wanted", id)
			}
		}
	}
	p.a.Post(func() { p.push(p.soundScreen()) })
	s := page("sound", func(ui.Screen) bool { return true })
	if n := node(s, ui.SettingRingtone); n.Title != "Ringtone" || n.Subtitle != "Default tone" || len(n.Actions) != 1 {
		t.Fatalf("the ringtone's row: %+v", n)
	}
	if n := node(s, ui.SettingNotifySound); n.Title != "Notification sound" || n.Subtitle != "Default tone" {
		t.Fatalf("the notification sound's row: %+v", n)
	}
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: "sound", Node: ui.SettingRingtone, Action: ui.ActionOpen}) })
	m := <-reqs
	var list ui.MediaListArgs
	if err := json.Unmarshal(m.Args, &list); err != nil || m.Cap != ui.CapMediaList2 || list.Kind != ui.MediaAudio || list.Offset != 0 {
		t.Fatalf("asked %s %s", m.Cap, m.Args)
	}
	answer(m, ui.MediaPage{Total: 2, Items: []ui.MediaItem{
		{ID: midi, Kind: ui.MediaAudio, Title: "Test tone 440 Hz", Format: "MIDI", LenMS: 3000},
		{ID: "demo:1", Kind: ui.MediaAudio, Title: "Demo"}}})
	picker := page(toneScreenPrefix+ui.SettingRingtone, func(s ui.Screen) bool { return !s.Busy })
	if n := node(picker, "t:"); n.Title != "Default tone" || n.Trailing != "✓" {
		t.Fatalf("the tone's row: %+v", picker.Body)
	}
	if n := node(picker, "t:"+midi); n.Title != "Test tone 440 Hz" || n.Subtitle != "MIDI" || n.Trailing != "" {
		t.Fatalf("the MIDI file's row: %+v", picker.Body)
	}
	if n := node(picker, "t:demo:1"); n.ID != "" {
		t.Fatalf("a demo track listed: %+v", n)
	}
	p.a.Post(func() { p.action(sdk.ActionEvent{Screen: picker.ID, Node: "t:" + midi, Action: "pick"}) })
	m = <-reqs
	var set ui.SettingArgs
	if err := json.Unmarshal(m.Args, &set); err != nil || m.Cap != ui.CapSettingsSet || set.Key != ui.SettingRingtone || set.Text != midi {
		t.Fatalf("sent %s %s", m.Cap, m.Args)
	}
	var st settings
	st.Sound.Ringtone = pickedTone{ID: midi, Name: "tone"}
	answer(m, st)
	page("sound", func(s ui.Screen) bool { return node(s, ui.SettingRingtone).Subtitle == "Test tone 440 Hz" })
}
