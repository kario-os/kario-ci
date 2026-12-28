package shell

import (
	"errors"
	"path"
	"strings"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The ringtone and the notification sound are the system's tones unless
// the user picked a track of the music library for them in Settings ›
// Sound and vibration (settings.set ringtone and notify_sound: the
// track's media ID, "" the tone); an alarm rings with its own track where
// it has one (alarm.set's sound). audiod plays a picked track as it plays
// Music's (audio/hifi; a MIDI file synthesized by phone-midi), the
// ringtone and an alarm over and over until quieted; a track gone from
// the library, or one audiod does not play, gives the tone.

// pickedTrack is the media ID picked in place of tone for the sound of
// key, "" none: a ringing alarm's is its own.
func (c *Core) pickedTrack(key, tone string) string {
	switch tone {
	case "ringtone":
		return c.settings.Ringtone
	case "notify":
		return c.settings.NotifySound
	case "alarm":
		for _, o := range c.overlays {
			if a, ok := o.(*alarmOverlay); ok && "alarm:"+a.entry.ID == key {
				return a.entry.Sound
			}
		}
	}
	return ""
}

var errNotInLibrary = errors.New("not in the music library")

// playPicked has audiod play music track id as tone in category, into s;
// off the loop (finding the track may scan the library).
func (c *Core) playPicked(id, tone, category string, s *audio.Stream) error {
	t, ok := c.music().find(id)
	if !ok {
		return errNotInLibrary
	}
	req := map[string]any{"app": "system", "name": tone, "category": category, "track": t.spec(""), "loop": tone == "ringtone" || tone == "alarm"}
	return c.audioRPC(svc.AudioPlay, req, s)
}

// playSound has audiod play tone in category into s: the track the user
// picked for it, or the tone.
func (c *Core) playSound(picked, tone, category string, s *audio.Stream) error {
	if picked != "" {
		err := c.playPicked(picked, tone, category, s)
		if err == nil {
			return nil
		}
		c.log.Printf("sound: %s: track %s not played (%v), the tone instead", tone, musicRef(picked), err)
	}
	return c.audioRPC(svc.AudioPlay, map[string]string{"app": "system", "name": tone, "category": category, "source": "tone:" + tone}, s)
}

// soundSetting is settings.set ringtone and notify_sound: a track of the
// music library, or "" for the tone; reply gets the outcome. False for
// the other keys.
func (c *Core) soundSetting(args ui.SettingArgs, reply func(error)) bool {
	if args.Key != ui.SettingRingtone && args.Key != ui.SettingNotifySound {
		return false
	}
	set := func() {
		was := c.settings.clone()
		if args.Key == ui.SettingRingtone {
			c.settings.Ringtone = args.Text
		} else {
			c.settings.NotifySound = args.Text
		}
		reply(c.keepSettings(was))
	}
	if args.Text == "" {
		set()
		return true
	}
	go func() {
		_, ok := c.music().find(args.Text)
		c.Post(func() {
			if !ok {
				reply(errors.New(tr.T("That track is no longer in the music library")))
				return
			}
			set()
		})
	}()
	return true
}

// pickedView is settings.get's "sound" entry of a picked track: its ID and
// its file's name. Not the title: the library's lock is held through a
// scan, which settings.get on the loop must not wait for.
func pickedView(id string) map[string]string {
	name := path.Base(strings.TrimPrefix(id, "music:"))
	if id == "" {
		name = ""
	}
	return map[string]string{"id": id, "name": strings.TrimSuffix(name, path.Ext(name))}
}
