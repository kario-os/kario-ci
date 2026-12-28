package main

import (
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Sound and vibration › Ringtone and Notification sound
// (20-system-apps.md): the phone's tone or a track of the music library
// (media.list@2), a MIDI file among them; the system plays a picked
// ringtone over and over and falls back to the tone when the track is
// gone.

// pickedTone is settings.get's "sound" entry of a pick: the track's media
// ID ("" the tone) and its file's name.
type pickedTone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// tonePicker is the picker page's list of the library's tracks; gen
// tells a later opening's reads from an earlier one's.
type tonePicker struct {
	key    string
	gen    int
	tracks []ui.MediaItem
	done   bool
	err    error
}

// maxToneTracks bounds the picker's list (pages of media.list@2).
const maxToneTracks = 2000

// toneScreenPrefix: the picker's page is "tone:<setting key>".
const toneScreenPrefix = "tone:"

func toneTitle(key string) string {
	if key == ui.SettingRingtone {
		return tr.T("Ringtone")
	}
	return tr.T("Notification sound")
}

func (p *app) tonePick(key string) pickedTone {
	if key == ui.SettingRingtone {
		return p.s.Sound.Ringtone
	}
	return p.s.Sound.NotifySound
}

// toneName is what a row says of a pick: the track's title where the
// picker read it, else its file's name.
func (p *app) toneName(t pickedTone) string {
	if t.ID == "" {
		return tr.T("Default tone")
	}
	for _, it := range p.tones.tracks {
		if it.ID == t.ID && it.Title != "" {
			return it.Title
		}
	}
	return t.Name
}

// toneRows are the sound page's two rows.
func (p *app) toneRows() []ui.Node {
	var out []ui.Node
	for _, k := range []string{ui.SettingRingtone, ui.SettingNotifySound} {
		out = append(out, ui.Node{Kind: ui.KindItem, ID: k, Title: toneTitle(k), Subtitle: p.toneName(p.tonePick(k)),
			Actions: []ui.Action{sdk.Open(tr.T("Choose"))}})
	}
	return out
}

func (p *app) toneScreen() ui.Screen {
	key := p.tones.key
	s := ui.Screen{ID: toneScreenPrefix + key, Title: toneTitle(key)}
	cur := p.tonePick(key).ID
	row := func(id, title, sub string) ui.Node {
		n := ui.Node{Kind: ui.KindItem, ID: "t:" + id, Title: title, Subtitle: sub, Actions: []ui.Action{{ID: "pick", Label: tr.T("Choose"), Primary: true}}}
		if id == cur {
			n.Trailing = "✓"
		}
		return n
	}
	s.Body = append(s.Body, row("", tr.T("Default tone"), tr.T("The phone's own sound")))
	for _, it := range p.tones.tracks {
		sub := it.Format
		if it.Artist != "" {
			sub = it.Artist + " · " + sub
		}
		s.Body = append(s.Body, row(it.ID, it.Title, sub))
	}
	switch {
	case p.tones.err != nil:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The music library could not be read: %s", sdk.Reason(p.tones.err))))
	case !p.tones.done:
		s.Busy = true
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Reading the music library…")))
	case len(p.tones.tracks) == 0:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music on this phone yet: tracks copied into Music (MIDI files too) can be picked here.")))
	}
	return s
}

// loadTones reads the library's tracks page by page, the page updated as
// they come.
func (p *app) loadTones(key string) {
	gen := p.tones.gen + 1
	p.tones = tonePicker{key: key, gen: gen}
	pk := &p.tones
	var more func(offset int)
	more = func(offset int) {
		var page ui.MediaPage
		p.a.Go(ui.CapMediaList2, ui.MediaListArgs{Kind: ui.MediaAudio, Offset: offset, Limit: ui.MediaPageMax}, &page, func(err error) {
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
				pk.done = page.Next <= offset || len(pk.tracks) >= maxToneTracks
				if !pk.done {
					more(page.Next)
				}
			}
			p.a.Update(p.toneScreen())
		})
	}
	more(0)
}

func (p *app) toneAction(e sdk.ActionEvent) bool {
	switch {
	case e.Screen == "sound" && (e.Node == ui.SettingRingtone || e.Node == ui.SettingNotifySound):
		p.loadTones(e.Node)
		p.push(p.toneScreen())
	case strings.HasPrefix(e.Screen, toneScreenPrefix) && e.Action == "pick" && strings.HasPrefix(e.Node, "t:"):
		key, id := strings.TrimPrefix(e.Screen, toneScreenPrefix), strings.TrimPrefix(e.Node, "t:")
		p.a.Go(ui.CapSettingsSet, ui.SettingArgs{Key: key, Text: id}, &p.s, func(err error) {
			if err != nil {
				p.notKept(err, sdk.Reason(err))
			}
			p.a.Update(p.toneScreen())
			p.a.Update(p.soundScreen())
		})
	default:
		return false
	}
	return true
}
