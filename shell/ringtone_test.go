package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/musicfile"
	"github.com/kario-os/kario/media/testmedia"
	"github.com/kario-os/kario/ui"
)

// A MIDI file copied into Music is in the library with its length; picked
// in Settings as the ringtone and the notification sound, a call's ring
// has audiod play it over and over and a notification once. settings.set
// takes only a track of the library; one gone from it rings with the tone
// again, as does "". Before 2026-12-21 the library left MIDI files out and
// the tones alone played.
func TestPickedRingtone(t *testing.T) {
	f := &lateRequests{streams: map[string]audio.Stream{}}
	c := subscribedCore(t, f)
	dir := filepath.Join(c.musicDir(), "Tones")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "tone.mid")
	if err := os.WriteFile(file, testmedia.MIDITone(), 0o600); err != nil {
		t.Fatal(err)
	}
	const id = "music:Tones/tone.mid"
	tracks := c.music().scan()
	i := slices.IndexFunc(tracks, func(t musicTrack) bool { return t.ID == id })
	if i < 0 {
		t.Fatalf("the MIDI file is not in the library: %+v", tracks)
	}
	if got := tracks[i]; got.LenMS != testmedia.Seconds*1000 || got.Codec != musicfile.MIDI || got.Format != "MIDI" || got.Title != "Test tone 440 Hz" {
		t.Errorf("the library lists %+v", got.MediaItem)
	}
	set := func(key, text string) error {
		var err error
		done := false
		if !c.soundSetting(ui.SettingArgs{Key: key, Text: text}, func(e error) { err, done = e, true }) {
			t.Fatalf("%s is no sound setting", key)
		}
		runJobsUntil(t, c, func() bool { return done }, func() string { return "settings.set did not answer" })
		return err
	}
	if err := set(ui.SettingRingtone, "music:Tones/none.mid"); err == nil || c.settings.Ringtone != "" {
		t.Errorf("a track not in the library taken: %v", err)
	}
	if err := set(ui.SettingRingtone, id); err != nil || c.settings.Ringtone != id {
		t.Fatalf("the ringtone: %v, %q", err, c.settings.Ringtone)
	}
	if err := set(ui.SettingNotifySound, id); err != nil || c.settings.NotifySound != id {
		t.Fatalf("the notification sound: %v, %q", err, c.settings.NotifySound)
	}
	if v, _ := c.soundView()[ui.SettingRingtone].(map[string]string); v["id"] != id || v["name"] != "tone" {
		t.Errorf("settings.get's ringtone %v", v)
	}
	c.sound("ring:1", "ringtone", audio.Ring)
	audiodAsked(t, f, "play track "+id+" loop")
	c.ping()
	audiodAsked(t, f, "play track "+id)
	runJobsUntil(t, c, func() bool { return c.sysStream["ring:1"] != "" }, func() string { return "the ringtone's stream is not the Shell's" })
	c.quiet("ring:1")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if tracks := c.music().scan(); slices.ContainsFunc(tracks, func(t musicTrack) bool { return t.ID == id }) {
		t.Fatal("the removed file is still in the library")
	}
	c.sound("ring:2", "ringtone", audio.Ring)
	audiodAsked(t, f, "play tone:ringtone")
	runJobsUntil(t, c, func() bool { return c.sysStream["ring:2"] != "" }, func() string { return "the tone's stream is not the Shell's" })
	c.quiet("ring:2")
	if err := set(ui.SettingRingtone, ""); err != nil || c.settings.Ringtone != "" {
		t.Errorf("back to the tone: %v, %q", err, c.settings.Ringtone)
	}
}

// audiodAsked waits for f, as audiod, to have been asked for want.
func audiodAsked(t *testing.T, f *lateRequests, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		got := slices.Clone(f.got)
		f.mu.Unlock()
		if slices.Contains(got, want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("audiod got %q, want %q", got, want)
		}
	}
}

// An alarm set with a track of the music library (alarm.set's sound, as
// Clock's edit page sets it) rings with it, over and over as the ringtone
// does, and again on the next audiod when audiod restarts; the alarms'
// file keeps it. Snoozed, the track then deleted, it rings again with the
// alarm tone, a line in the log naming the track by its ref. alarm.set
// takes no sound but a track of the library. Before 2026-12-25 every alarm
// rang with the tone.
func TestAlarmRingsWithItsTrack(t *testing.T) {
	f := &lateRequests{run: "run1", streams: map[string]audio.Stream{}}
	c := subscribedCore(t, f)
	logs := &syncBuffer{}
	c.log.SetOutput(logs)
	file := filepath.Join(c.cfg.StateDir, "alarms.json")
	c.alarms = loadAlarms(file, t.Logf)
	t.Cleanup(func() {
		if !c.alarms.w.flush(raceScale * time.Minute) {
			t.Error("the alarms still being written")
		}
	})
	track := filepath.Join(c.musicDir(), "Tones", "tone.mid")
	if err := os.MkdirAll(filepath.Dir(track), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(track, testmedia.MIDITone(), 0o600); err != nil {
		t.Fatal(err)
	}
	const id = "music:Tones/tone.mid"
	clock := &App{M: &Manifest{ID: appClock, Name: "Clock"}}
	set := func(a ui.Alarm) (ui.Alarm, error) {
		var got ui.Alarm
		var err error
		c.broker.dispatchPhone(clock, req(ui.CapAlarmSet, a), func(v any, e error) { got, _ = v.(ui.Alarm); err = e })
		return got, err
	}
	a, err := set(ui.Alarm{Time: c.now().Add(time.Minute).Format("15:04"), Label: "Up", Sound: id, On: true})
	if err != nil || a.Sound != id {
		t.Fatalf("alarm.set answered %+v, %v", a, err)
	}
	if kept := loadAlarms(file, t.Logf).of(appClock); len(kept) != 1 || kept[0].Sound != id {
		t.Fatalf("the alarms' file keeps %+v", kept)
	}
	ring := func() {
		t.Helper()
		e := c.alarms.list[0]
		c.SetClockSkew(e.Next.Sub(c.now()) + time.Second)
		c.fireAlarms()
		runJobsUntil(t, c, func() bool { return c.sysStream["alarm:"+e.ID] != "" }, func() string { return "the alarm's stream is not the Shell's" })
	}
	ring()
	audiodAsked(t, f, "play track "+id+" loop")
	audiodGone(t, c, f)
	key := "alarm:" + a.ID
	runJobsUntil(t, c, func() bool { return strings.HasSuffix(c.sysStream[key], ".run2") },
		func() string {
			return fmt.Sprintf("the alarm plays as %q; want it started again on the next audiod", c.sysStream[key])
		})
	f.mu.Lock()
	got := slices.Clone(f.got)
	f.mu.Unlock()
	plays := 0
	for _, r := range got {
		if r == "play track "+id+" loop" {
			plays++
		}
	}
	if plays != 2 {
		t.Errorf("audiod got %q; want the track played once on each audiod", got)
	}
	c.Key(Named(KeyEsc))
	if err := os.Remove(track); err != nil {
		t.Fatal(err)
	}
	if tracks := c.music().scan(); slices.ContainsFunc(tracks, func(t musicTrack) bool { return t.ID == id }) {
		t.Fatal("the removed file is still in the library")
	}
	ring()
	audiodAsked(t, f, "play tone:alarm")
	if want := "sound: alarm: track " + musicRef(id) + " not played (not in the music library), the tone instead"; !strings.Contains(logs.String(), want) {
		t.Errorf("the log lacks %q:\n%s", want, logs.String())
	}
	c.Key(Named(KeyEnter))
	if _, err := set(ui.Alarm{Time: "07:30", Sound: "media:1", On: true}); err == nil || len(c.alarms.list) != 1 {
		t.Errorf("a sound not of the music library taken: %v", err)
	}
}
