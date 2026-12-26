// Music: the media library's tracks by album, artist and folder, the
// format of each (FLAC 24/96, DSD64, SACD), a now-playing screen that says
// how the sound reaches the card (bit-perfect, DoP, mixed), and background
// playback. Sound comes from phone-audiod through the shell; a list plays
// as a queue that runs from one track into the next without a gap (the
// next track is queued while the current one plays). The "audio"
// background mode keeps the app running while a song plays, and the focus
// policy pauses it for calls, ringtones and alarms.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Settings, kept in the app's data directory.
type settings struct {
	ReplayGain string `json:"replaygain"` // "" off | track | album
	DSD        string `json:"dsd"`        // auto | dop | pcm
}

const seekStep = 10000

type player struct {
	app   *sdk.App
	lib   []track
	queue []int // the list playing, into lib
	cur   int   // index into queue, -1 when nothing was started
	// queueIDs: the queue by media ID while the library is read again.
	queueIDs []string
	stream   string
	// starting: the latest start's stream is still to come; held is a
	// Pause, Play or Stop pressed meanwhile (as one track ends and the
	// queue starts the next), done to that stream when it comes.
	starting bool
	held     string
	// seq names the latest start: an earlier one's stream is replaced by
	// it. last is a stream that may still sound until the latest start
	// has its own (the one it replaces), stopped should that start fail.
	seq  int
	last string
	// failed: why the track on the now-playing screen could not start.
	failed string
	// state is what the user asked for (playing | paused | stopped),
	// shown at once; audiod's events then say what it is.
	state  string
	byFoc  bool
	posMS  int
	lenMS  int
	output string
	onNow  bool
	set    settings
	// buffering: audiod's sound waits for its decoder (starting, behind).
	buffering bool
	// loading: a load's pages are being read.
	loading bool
}

func clock(msec int) string { return fmt.Sprintf("%d:%02d", msec/60000, msec/1000%60) }

func (p *player) playing() *track {
	if p.cur < 0 || p.cur >= len(p.queue) {
		return nil
	}
	return &p.lib[p.queue[p.cur]]
}

func (p *player) settingsPath() string { return filepath.Join(p.app.DataDir, "settings.json") }

func (p *player) loadSettings() {
	p.set = settings{DSD: "auto"}
	if raw, err := os.ReadFile(p.settingsPath()); err == nil {
		_ = json.Unmarshal(raw, &p.set)
	}
}

var writeFile = statefile.Write

// saveSettings keeps the settings for the next start. A write the full
// disk refused has the system say so (its dialog, else its sentence; the
// app's own where the system cannot say): the settings stay in force, and
// the next change writes them all.
func (p *player) saveSettings() {
	raw, _ := json.Marshal(p.set)
	err := writeFile(p.settingsPath(), raw, 0o600)
	if err == nil {
		return
	}
	log.Print(err)
	if !sdk.StorageFull(err) {
		return
	}
	told, e := p.app.TellStorageFull()
	switch {
	case e != nil:
		p.app.Toast(tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again."))
	case !told.Shown:
		p.app.Toast(told.Text)
	}
}

// trackNode is a track in a list. Its ID is the track's own, not its
// place: the library grows while it is indexed, and a press must play the
// track it was on.
func (p *player) trackNode(t track, sub string) ui.Node {
	node := ui.Node{Kind: ui.KindItem, ID: "t:" + t.ID, Icon: tr.T("♪"), Title: t.Title, Subtitle: sub,
		Trailing: clock(t.LenMS), Actions: []ui.Action{{ID: "play", Label: tr.T("Play"), Primary: true}, {ID: "info", Label: tr.T("Track info"), Key: "i"}}}
	if cur := p.playing(); cur != nil && cur.ID == t.ID && p.state != ui.PlayStopped {
		node.Badge = map[string]string{ui.PlayPlaying: tr.T("Playing"), ui.PlayPaused: tr.T("Paused")}[p.state]
	}
	return node
}

func (t track) line() string {
	parts := []string{t.artist()}
	if t.Format != "" {
		parts = append(parts, t.Format)
	}
	return strings.Join(parts, " · ")
}

// listIndex is where the track a node shows is in its screen's list.
func (p *player) listIndex(screen, node string) (int, bool) {
	id, ok := strings.CutPrefix(node, "t:")
	if !ok {
		return 0, false
	}
	for i, li := range p.list(screen) {
		if p.lib[li].ID == id {
			return i, true
		}
	}
	return 0, false
}

// list is the tracks a screen shows, in order (what plays as the queue).
func (p *player) list(screen string) []int {
	as := albums(p.lib)
	switch {
	case screen == "list" || screen == "tracks":
		out := make([]int, len(p.lib))
		for i := range out {
			out[i] = i
		}
		return out
	case strings.HasPrefix(screen, "album:"):
		for _, a := range as {
			if a.key == strings.TrimPrefix(screen, "album:") {
				return a.tracks
			}
		}
	case strings.HasPrefix(screen, "artist:"):
		for _, a := range artists(p.lib, as) {
			if a.name == strings.TrimPrefix(screen, "artist:") {
				return a.tracks
			}
		}
	case strings.HasPrefix(screen, "folder:"):
		_, ts := folder(p.lib, strings.TrimPrefix(screen, "folder:"))
		return ts
	}
	return nil
}

func (p *player) homeScreen() ui.Screen {
	s := ui.Screen{ID: "list", Title: tr.T("Music"), Actions: []ui.Action{
		{ID: "albums", Label: tr.T("Albums"), Key: "a"},
		{ID: "artists", Label: tr.T("Artists"), Key: "r"},
		{ID: "folders", Label: tr.T("Folders"), Key: "f"},
		{ID: "settings", Label: tr.T("Playback settings"), Key: "g"},
	}}
	if t := p.playing(); t != nil && p.state != ui.PlayStopped {
		s.Right = "now"
		s.Actions = append(s.Actions, ui.Action{ID: "now", Label: tr.T("Now playing"), Key: "o"})
	}
	if len(p.lib) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music in the media library. Copy some from a computer into Music over USB.")))
		return s
	}
	// The system keeps a page's first nodes only, and every track of a
	// large library in one page message could pass wire.MaxLine.
	lib := p.lib
	if len(lib) > ui.MaxScreenNodes {
		lib = lib[:ui.MaxScreenNodes-1]
	}
	for _, t := range lib {
		s.Body = append(s.Body, p.trackNode(t, t.line()))
	}
	if len(lib) < len(p.lib) {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The first %d of %d tracks: the others are under Albums, Artists and Folders", len(lib), len(p.lib))))
	}
	return s
}

func (p *player) albumsScreen() ui.Screen {
	s := ui.Screen{ID: "albums", Title: tr.T("Albums")}
	for _, a := range albums(p.lib) {
		sub := a.artist
		if a.year != "" {
			sub += " · " + a.year
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "a:" + a.key, Icon: tr.T("◉"), Title: a.title, Subtitle: sub,
			Badge: quality(p.lib, a.tracks), Trailing: tr.T("%d tracks", len(a.tracks)), Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music in the media library. Copy some from a computer into Music over USB.")))
	}
	return s
}

func (p *player) artistsScreen() ui.Screen {
	s := ui.Screen{ID: "artists", Title: tr.T("Artists")}
	for _, a := range artists(p.lib, albums(p.lib)) {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "r:" + a.name, Title: a.name,
			Subtitle: tr.T("%d albums", a.albums), Trailing: tr.T("%d tracks", len(a.tracks)), Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music in the media library. Copy some from a computer into Music over USB.")))
	}
	return s
}

func (p *player) albumScreen(a album) ui.Screen {
	s := ui.Screen{ID: "album:" + a.key, Title: a.title}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, a.artist+" · "+quality(p.lib, a.tracks)))
	for _, i := range a.tracks {
		t := p.lib[i]
		sub := t.Format
		if t.Artist != "" && t.Artist != a.artist {
			sub = t.Artist + " · " + sub
		}
		node := p.trackNode(t, sub)
		if t.Number > 0 {
			node.Icon = fmt.Sprint(t.Number)
		}
		s.Body = append(s.Body, node)
	}
	return s
}

func (p *player) artistScreen(a artist) ui.Screen {
	s := ui.Screen{ID: "artist:" + a.name, Title: a.name}
	last := ""
	for _, i := range a.tracks {
		t := p.lib[i]
		if t.album() != last {
			last = t.album()
			s.Body = append(s.Body, sdk.Section(last))
		}
		s.Body = append(s.Body, p.trackNode(t, t.Format))
	}
	return s
}

func (p *player) folderScreen(dir string) ui.Screen {
	title := tr.T("Folders")
	if dir != "" {
		title = path.Base(dir)
	}
	s := ui.Screen{ID: "folder:" + dir, Title: title}
	subs, ts := folder(p.lib, dir)
	for _, sub := range subs {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "d:" + sub, Icon: tr.T("▸"), Title: path.Base(sub), Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	}
	for _, i := range ts {
		t := p.lib[i]
		s.Body = append(s.Body, p.trackNode(t, t.line()))
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No music in the media library. Copy some from a computer into Music over USB.")))
	}
	return s
}

// The playback settings' values, in the order their rows' menus list them
// and ← → step through them.
var (
	gainValues = []string{"", "track", "album"}
	dsdValues  = []string{"auto", "dop", "pcm"}
)

func gainLabel(v string) string {
	return map[string]string{"": tr.T("Off"), "track": tr.T("Track gain"), "album": tr.T("Album gain")}[v]
}

func dsdLabel(v string) string {
	return map[string]string{"auto": tr.T("Native DSD, else PCM"), "dop": tr.T("DoP (DSD over PCM)"), "pcm": tr.T("Always PCM")}[v]
}

// settingsScreen: each setting is a choice row, its values' actions the
// row's ID and ":" and the value; ← → step through them. The value in
// force is the subtitle, not the row's end, where the DSD ones do not fit.
func (p *player) settingsScreen() ui.Screen {
	row := func(id, title, cur string, values []string, label func(string) string) ui.Node {
		acts := append(sdk.Choices(id+":", cur, values, label),
			ui.Action{ID: "step-next", Label: tr.T("Next option"), Key: "right", Hidden: true},
			ui.Action{ID: "step-prev", Label: tr.T("Previous option"), Key: "left", Hidden: true})
		return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: label(cur), Actions: acts}
	}
	return ui.Screen{ID: "settings", Title: tr.T("Playback settings"), Body: []ui.Node{
		row("replaygain", tr.T("ReplayGain"), p.set.ReplayGain, gainValues, gainLabel),
		row("dsd", tr.T("DSD output"), p.set.DSD, dsdValues, dsdLabel),
		sdk.Styled(ui.StyleDim, tr.T("Bit-perfect: with media volume at its highest and ReplayGain off, a track goes to the sound card unchanged at its own rate and depth. DoP is only for a DAC that plays DSD: others play it as loud noise.")),
	}}
}

func (p *player) infoScreen(t track) ui.Screen {
	field := func(k, v string) ui.Node { return ui.Node{Kind: ui.KindItem, Title: k, Subtitle: v} }
	body := []ui.Node{
		field(tr.T("Title"), t.Title),
		field(tr.T("Artist"), t.artist()),
		field(tr.T("Album"), t.album()),
		field(tr.T("Format"), t.Format),
		field(tr.T("Duration"), clock(t.LenMS)),
	}
	if t.Rate > 0 {
		body = append(body, field(tr.T("Sample rate"), fmt.Sprintf("%g kHz", float64(t.Rate)/1000)))
	}
	if t.Bits > 1 {
		body = append(body, field(tr.T("Bit depth"), fmt.Sprintf("%d bit", t.Bits)))
	}
	if t.Channels > 0 {
		body = append(body, field(tr.T("Channels"), fmt.Sprint(t.Channels)))
	}
	switch t.From {
	case "cue":
		body = append(body, field(tr.T("Source"), tr.T("A track of a cue sheet")))
	case "sacd":
		body = append(body, field(tr.T("Source"), tr.T("A track of an SACD image")))
	}
	if t.Folder != "" {
		body = append(body, field(tr.T("Folder"), t.Folder))
	}
	if t.ReplayGain {
		body = append(body, field(tr.T("ReplayGain"), tr.T("In the tags")))
	}
	return ui.Screen{ID: "info", Title: tr.T("Track info"), Body: body}
}

// waiting: the track is to play and its stream is not there yet.
func (p *player) waiting() bool { return p.starting && p.state == ui.PlayPlaying }

func (p *player) nowScreen() ui.Screen {
	t := p.playing()
	status := map[string]string{ui.PlayPlaying: tr.T("Playing"), ui.PlayPaused: tr.T("Playback paused"), ui.PlayStopped: tr.T("Playback stopped")}[p.state]
	style := ui.StyleAccent
	switch {
	case p.failed != "":
		status, style = tr.T("Cannot play: %s", p.failed), ui.StyleWarn
	case p.waiting():
		status = tr.T("Starting…")
	case p.byFoc:
		status = tr.T("Paused for a call or ringtone")
	case p.buffering && p.state == ui.PlayPlaying:
		status = tr.T("Buffering…")
	}
	toggle := tr.T("Pause")
	if p.state != ui.PlayPlaying {
		toggle = tr.T("Play")
	}
	length := p.lenMS
	if length == 0 {
		length = t.LenMS
	}
	frac := 0.0
	if length > 0 {
		frac = float64(p.posMS) / float64(length)
	}
	body := []ui.Node{
		{Kind: ui.KindText, Style: ui.StyleDisplay, Text: t.Title},
		{Kind: ui.KindText, Style: ui.StyleDim, Text: t.artist() + " · " + t.album()},
		{Kind: ui.KindText, Style: style, Text: status},
	}
	if t.Format != "" {
		line := t.Format
		if o := outputLabel(p.output, *t); o != "" && p.state == ui.PlayPlaying {
			line += " · " + o
		}
		body = append(body, ui.Node{Kind: ui.KindText, Style: ui.StyleDim, Text: line})
	}
	body = append(body, sdk.Progress("", frac, clock(p.posMS)+" / "+clock(length)), sdk.Button("toggle", toggle, "toggle"))
	return ui.Screen{ID: "now", Title: tr.T("Now playing"), Right: "next", Focus: "toggle", Layout: ui.LayoutCenter, Busy: p.waiting(), Actions: []ui.Action{
		{ID: "toggle", Label: toggle, Key: "p"},
		{ID: "next", Label: tr.T("Next"), Key: "right"},
		{ID: "prev", Label: tr.T("Previous"), Key: "left"},
		{ID: "fwd", Label: tr.T("Forward 10 s"), Key: "f"},
		{ID: "back", Label: tr.T("Back 10 s"), Key: "b"},
		{ID: "info", Label: tr.T("Track info"), Key: "i"},
		{ID: ui.OpStop, Label: tr.T("Stop"), Key: "s"},
	}, Body: body}
}

// refresh updates the screens that show playback.
func (p *player) refresh() {
	p.app.Update(p.homeScreen())
	if p.onNow && p.playing() != nil {
		p.app.Update(p.nowScreen())
	}
}

func (p *player) nextID() string {
	if p.cur+1 < len(p.queue) {
		return p.lib[p.queue[p.cur+1]].ID
	}
	return ""
}

// start plays queue[i], with the one after it queued.
func (p *player) start(queue []int, i int) {
	if i < 0 || i >= len(queue) {
		return
	}
	var s struct {
		ID        string `json:"id"`
		Output    string `json:"output"`
		Buffering bool   `json:"buffering"`
	}
	// The stream being replaced ends on its way out: that is not the track
	// finishing, so its events are ignored from here on.
	if p.stream != "" {
		p.last = p.stream
	}
	p.stream = ""
	p.queue, p.cur = queue, i
	p.starting = true
	p.seq++
	seq := p.seq
	p.held = ""
	p.state, p.byFoc, p.posMS, p.lenMS, p.output, p.failed, p.buffering = ui.PlayPlaying, false, 0, 0, "", "", false
	t := p.lib[queue[i]]
	args := ui.AudioPlayArgs{Media: t.ID, ReplayGain: p.set.ReplayGain, DSD: p.set.DSD}
	if i+1 < len(queue) && !t.demo() {
		args.Next = p.lib[queue[i+1]].ID
	}
	// The track's page comes with the key; its sound follows.
	if p.onNow {
		p.refresh()
	} else {
		p.onNow = true
		p.app.Push(p.nowScreen())
		p.app.Update(p.homeScreen())
	}
	p.app.Go(ui.CapAudioPlay, args, &s, func(err error) {
		if seq != p.seq {
			if err == nil {
				p.last = s.ID
			}
			return
		}
		held := p.held
		p.starting, p.held = false, ""
		if err != nil {
			p.state, p.failed = ui.PlayStopped, sdk.Reason(err)
			if p.last != "" {
				p.app.Go(ui.CapAudioControl, ui.AudioControlArgs{ID: p.last, Op: ui.OpStop}, nil, nil)
				p.last = ""
			}
			p.app.Toast(tr.T("Cannot play: %s", sdk.Reason(err)))
			p.refresh()
			return
		}
		p.stream, p.last, p.output, p.buffering = s.ID, "", s.Output, s.Buffering
		if held != "" {
			p.control(ui.AudioControlArgs{Op: held}, nil)
		}
		p.refresh()
	})
}

// control has audiod do a; undo, if any, puts back what the press showed
// when audiod refuses.
func (p *player) control(a ui.AudioControlArgs, undo func()) {
	if p.stream == "" {
		if p.starting && (a.Op == ui.OpPause || a.Op == ui.OpResume || a.Op == ui.OpStop) {
			p.held = a.Op
		} else if undo != nil {
			undo()
		}
		return
	}
	a.ID = p.stream
	p.app.Go(ui.CapAudioControl, a, nil, func(err error) {
		if err != nil {
			p.app.Toast(sdk.Reason(err))
			if undo != nil {
				undo()
			}
		}
	})
}

// press shows the state a key asks for at once and has audiod follow.
func (p *player) press(state, op string) {
	was, byFoc := p.state, p.byFoc
	p.state, p.byFoc = state, false
	p.refresh()
	p.control(ui.AudioControlArgs{Op: op}, func() {
		p.state, p.byFoc = was, byFoc
		p.refresh()
	})
}

type streamEvent struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	ByFocus   bool   `json:"by_focus"`
	PosMS     int    `json:"pos_ms"`
	LenMS     int    `json:"len_ms"`
	Media     string `json:"media"`
	Output    string `json:"output"`
	Buffering bool   `json:"buffering"`
}

func (p *player) onAudio(e streamEvent) {
	if e.ID != p.stream || p.stream == "" {
		return
	}
	p.posMS, p.lenMS, p.byFoc, p.buffering = e.PosMS, e.LenMS, e.ByFocus, e.Buffering
	if e.Output != "" {
		p.output = e.Output
	}
	if t := p.playing(); t != nil && e.Media != "" && e.Media != t.ID && e.State != ui.PlayEnded {
		// The queue moved on by itself: queue the one after.
		for k := p.cur + 1; k < len(p.queue); k++ {
			if p.lib[p.queue[k]].ID == e.Media {
				p.cur = k
				p.control(ui.AudioControlArgs{Op: ui.OpQueue, Next: p.nextID(), ReplayGain: p.set.ReplayGain}, nil)
				break
			}
		}
	}
	switch e.State {
	case ui.PlayEnded:
		// The queue plays on by itself between library tracks; a track
		// ends here when nothing could be queued after it (a demo track).
		p.stream = ""
		if p.state == ui.PlayPlaying && p.cur+1 < len(p.queue) {
			p.start(p.queue, p.cur+1)
			return
		}
		p.state = ui.PlayStopped
	default:
		p.state = e.State
	}
	p.refresh()
}

// load reads the library page by page. The first time the list changes it
// goes to show (Reset as the app starts), each later time to refresh. A
// load asked for while one runs is not started: the pages that one still
// reads come after. While the list is empty each page shows as it comes,
// until a screen is full; one that is there stays until the new one is
// whole, so the queue's indexes keep to the list they were made in.
func (p *player) load(show func(ui.Screen)) {
	if p.loading {
		return
	}
	p.loading = true
	every, shown := len(p.lib) == 0, false
	pg := &pager{app: p.app, kind: ui.MediaAudio}
	var step func(error)
	step = func(err error) {
		end := err != nil || pg.done
		if end || every && !pg.restarted && len(p.lib) < ui.MaxScreenNodes {
			lib := make([]track, len(pg.items))
			for i, it := range pg.items {
				lib[i] = track{it}
			}
			p.setLib(lib)
			if shown {
				p.refresh()
			} else {
				shown = true
				show(p.homeScreen())
			}
		}
		if end {
			p.loading = false
			return
		}
		pg.more(step)
	}
	pg.more(step)
}

// setLib replaces the library, keeping of the queue what is still in it.
func (p *player) setLib(lib []track) {
	cur := p.playing()
	p.queueIDs = p.queueIDs[:0]
	for _, i := range p.queue {
		p.queueIDs = append(p.queueIDs, p.lib[i].ID)
	}
	p.lib = lib
	if cur == nil {
		return
	}
	// The queue's indexes were into the old list: keep what still exists.
	ids := map[string]int{}
	for i, t := range lib {
		ids[t.ID] = i
	}
	var q []int
	at := -1
	for k, old := range p.queueIDs {
		if i, ok := ids[old]; ok {
			if k == p.cur {
				at = len(q)
			}
			q = append(q, i)
		}
	}
	p.queue, p.cur = q, at
}

// setting is the value in force and the values of the setting of row node.
func (p *player) setting(node string) (string, []string) {
	switch node {
	case "replaygain":
		return p.set.ReplayGain, gainValues
	case "dsd":
		return p.set.DSD, dsdValues
	}
	return "", nil
}

// choose puts value in force for the setting of row node and keeps it.
func (p *player) choose(node, value string) {
	cur, values := p.setting(node)
	if value == cur || !slices.Contains(values, value) {
		return
	}
	switch node {
	case "replaygain":
		p.set.ReplayGain = value
		if p.stream != "" {
			p.control(ui.AudioControlArgs{Op: ui.OpQueue, Next: p.nextID(), ReplayGain: p.set.ReplayGain}, nil)
		}
	case "dsd":
		p.set.DSD = value
		p.control(ui.AudioControlArgs{Op: ui.OpOptions, DSD: p.set.DSD}, nil)
	}
	p.saveSettings()
	p.app.Update(p.settingsScreen())
}

// step chooses the value after (by 1) or before (-1) the one in force of
// row node, round from either end.
func (p *player) step(node string, by int) {
	cur, values := p.setting(node)
	if len(values) > 0 {
		i := max(slices.Index(values, cur), 0)
		p.choose(node, values[(i+by+len(values))%len(values)])
	}
}

func (p *player) action(e sdk.ActionEvent) {
	switch e.Action {
	case "play":
		if i, ok := p.listIndex(e.Screen, e.Node); ok {
			p.start(p.list(e.Screen), i)
		}
	case "info":
		if i, ok := p.listIndex(e.Screen, e.Node); ok {
			p.app.Push(p.infoScreen(p.lib[p.list(e.Screen)[i]]))
		} else if t := p.playing(); t != nil {
			p.app.Push(p.infoScreen(*t))
		}
	case ui.ActionOpen:
		switch {
		case strings.HasPrefix(e.Node, "a:"):
			for _, a := range albums(p.lib) {
				if "a:"+a.key == e.Node {
					p.app.Push(p.albumScreen(a))
				}
			}
		case strings.HasPrefix(e.Node, "r:"):
			for _, a := range artists(p.lib, albums(p.lib)) {
				if "r:"+a.name == e.Node {
					p.app.Push(p.artistScreen(a))
				}
			}
		case strings.HasPrefix(e.Node, "d:"):
			p.app.Push(p.folderScreen(strings.TrimPrefix(e.Node, "d:")))
		}
	case "albums":
		p.app.Push(p.albumsScreen())
	case "artists":
		p.app.Push(p.artistsScreen())
	case "folders":
		p.app.Push(p.folderScreen(""))
	case "settings":
		p.app.Push(p.settingsScreen())
	case "step-next", "step-prev":
		p.step(e.Node, map[string]int{"step-next": 1, "step-prev": -1}[e.Action])
	case "now":
		if p.playing() != nil {
			p.onNow = true
			p.app.Push(p.nowScreen())
		}
	case "toggle":
		switch {
		case p.state == ui.PlayPlaying:
			p.press(ui.PlayPaused, ui.OpPause)
		case p.state == ui.PlayPaused:
			p.press(ui.PlayPlaying, ui.OpResume)
		default:
			if p.queue == nil {
				p.queue = p.list("list")
			}
			p.start(p.queue, max(0, p.cur))
		}
	case "next":
		if len(p.queue) > 0 {
			p.start(p.queue, (p.cur+1)%len(p.queue))
		}
	case "prev":
		if len(p.queue) > 0 {
			p.start(p.queue, (p.cur-1+len(p.queue))%len(p.queue))
		}
	case "fwd", "back":
		step := seekStep
		if e.Action == "back" {
			step = -step
		}
		at := max(0, p.posMS+step)
		if p.lenMS > 0 {
			at = min(at, p.lenMS-500)
		}
		p.posMS = at
		p.control(ui.AudioControlArgs{Op: ui.OpSeek, AtMS: int64(at)}, nil)
		p.refresh()
	case ui.OpStop:
		p.state = ui.PlayStopped
		p.control(ui.AudioControlArgs{Op: ui.OpStop}, nil)
		p.refresh()
	default:
		if v, ok := strings.CutPrefix(e.Action, e.Node+":"); ok && e.Screen == "settings" {
			p.choose(e.Node, v)
		}
	}
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	p := &player{app: app, cur: -1, state: ui.PlayStopped}
	p.loadSettings()
	app.OnStart = func(string) { p.load(app.Reset) }
	app.OnPopped = func(screen string) {
		if screen == "now" {
			p.onNow = false
		}
	}
	app.OnLifecycle = func(state string) {
		// Music copied in from a computer shows up when the app comes back.
		if state == ui.StateForeground {
			p.load(func(ui.Screen) { p.refresh() })
		}
	}
	app.OnEvent = func(name, value string) {
		if name == "media" {
			// The media keys (headset, keyboard) through the system.
			switch {
			case value == "next" && p.cur+1 < len(p.queue):
				p.start(p.queue, p.cur+1)
			case value == "previous" && p.cur > 0:
				p.start(p.queue, p.cur-1)
			}
			return
		}
		if name != "audio" {
			return
		}
		var e streamEvent
		if json.Unmarshal([]byte(value), &e) == nil {
			p.onAudio(e)
		}
	}
	app.OnAction = p.action
	// Progress: ask audiod once a second while the now-playing screen shows.
	go func() {
		for range time.Tick(time.Second) {
			app.Post(func() {
				if !p.onNow || p.stream == "" || p.state != ui.PlayPlaying {
					return
				}
				var st []streamEvent
				if app.Call(ui.CapAudioState, nil, &st) == nil {
					for _, s := range st {
						if s.ID == p.stream {
							p.onAudio(s)
						}
					}
				}
			})
		}
	}()
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}
