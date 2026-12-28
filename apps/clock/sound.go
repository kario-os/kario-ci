package main

import (
	"path"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// An alarm rings with the system's alarm tone or a track of the music
// library (ui.Alarm's Sound), chosen on the edit page's Sound row from the
// library's tracks (media.list@2), as Settings chooses the ringtone. The
// system falls back to the tone when the track is gone.

// soundScreen is the picker's page.
const soundScreen = "sound"

// maxSoundTracks bounds the picker's list (pages of media.list@2).
const maxSoundTracks = 2000

// soundPicker is the picker's list of the library's tracks; gen tells the
// open picker's reads from those of one opened before or closed.
type soundPicker struct {
	gen    int
	tracks []ui.MediaItem
	done   bool
	err    error
}

// soundName is what the Sound row says of id: the track's title where the
// picker read it, else its file's name.
func (c *clockApp) soundName(id string) string {
	if id == "" {
		return tr.T("Default tone")
	}
	for _, it := range c.sounds.tracks {
		if it.ID == id && it.Title != "" {
			return it.Title
		}
	}
	name := path.Base(strings.TrimPrefix(id, "music:"))
	return strings.TrimSuffix(name, path.Ext(name))
}

// soundRow is the edit page's row of the draft's sound.
func (c *clockApp) soundRow() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: "sound", Title: tr.T("Sound"), Subtitle: c.soundName(c.draft.sound),
		Actions: []ui.Action{sdk.Open(tr.T("Choose"))}}
}

func (c *clockApp) pickerScreen() ui.Screen {
	s := ui.Screen{ID: soundScreen, Title: tr.T("Sound")}
	cur := ""
	if c.draft != nil {
		cur = c.draft.sound
	}
	row := func(id, title, sub string) ui.Node {
		n := ui.Node{Kind: ui.KindItem, ID: "t:" + id, Title: title, Subtitle: sub, Actions: []ui.Action{{ID: "pick", Label: tr.T("Choose"), Primary: true}}}
		if id == cur {
			n.Trailing = "✓"
		}
		return n
	}
	s.Body = append(s.Body, row("", tr.T("Default tone"), tr.T("The phone's own sound")))
	for _, it := range c.sounds.tracks {
		sub := it.Format
		if it.Artist != "" {
			sub = it.Artist + " · " + sub
		}
		s.Body = append(s.Body, row(it.ID, it.Title, sub))
	}
	switch {
	case c.sounds.err != nil:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The music library could not be read: %s", sdk.Reason(c.sounds.err))))
	case !c.sounds.done:
		s.Busy = true
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Reading the music library…")))
	case len(c.sounds.tracks) == 0:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music on this phone yet: tracks copied into Music (MIDI files too) can be picked here.")))
	}
	return s
}

// openPicker pushes the picker and reads the library's tracks page by
// page, the page updated as they come.
func (c *clockApp) openPicker() {
	app := c.app
	gen := c.sounds.gen + 1
	c.sounds = soundPicker{gen: gen}
	pk := &c.sounds
	app.Push(c.pickerScreen())
	var more func(offset int)
	more = func(offset int) {
		var page ui.MediaPage
		app.Go(ui.CapMediaList2, ui.MediaListArgs{Kind: ui.MediaAudio, Offset: offset, Limit: ui.MediaPageMax}, &page, func(err error) {
			if pk.gen != gen {
				return
			}
			if err != nil {
				pk.err, pk.done = err, true
			} else {
				for _, it := range page.Items {
					if strings.HasPrefix(it.ID, "music:") {
						pk.tracks = append(pk.tracks, it)
					}
				}
				pk.done = page.Next <= offset || len(pk.tracks) >= maxSoundTracks
				if !pk.done {
					more(page.Next)
				}
			}
			app.Update(c.pickerScreen())
		})
	}
	more(0)
}

// pick makes the picker's row node the draft's sound and goes back to the
// edit page, which says it.
func (c *clockApp) pick(node string) {
	if c.draft == nil || !strings.HasPrefix(node, "t:") {
		return
	}
	c.draft.sound = strings.TrimPrefix(node, "t:")
	c.app.Update(c.editScreen())
	c.app.Pop()
}
