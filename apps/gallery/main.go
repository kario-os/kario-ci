// Gallery: the system media library, with the photos permission (a system
// app has it preset). Photos are drawn by the system from
// "media:<id>" and videos decoded by it (video.open); the app handles IDs,
// never pixels.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

func clock(ms int64) string { return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60) }

type gallery struct {
	app    *sdk.App
	photos []ui.MediaItem
	videos []ui.MediaItem
	// The video playing, on screen "play:<media id>".
	mu    sync.Mutex
	video ui.VideoState
	media string
	// pressed counts the presses on the player.
	pressed int
	// loading: a load's pages are being read.
	loading bool
	// viewing: the photo on view ("" with none). Its page follows which
	// way up the phone is held while it is there (orientation.watch,
	// asked for while watching): turn is the quarter turns clockwise the
	// photo is drawn turned to stay upright.
	viewing  string
	watching bool
	turn     int
	// from, to: the part of the grid's items its page carries (to 0: the
	// first gridPage). told: the system has said what of the grid shows
	// (ui.EventView); first: the first of its nodes it said showed.
	from, to int
	told     bool
	first    string
	// opened: the grid's tile the photo view or the player was opened
	// from ("" once the grid as the system holds it is stale); shown: the
	// photo or video on view last since, where the grid's focus goes as
	// they close.
	opened, shown string
}

// The grid's page carries gridWindow of the photos and videos at most:
// gridPage more come in at its end when one of its last gridAhead comes on
// the screen, and at its start when one of its first does
// (ui.Screen.View), those at the far end going. All are whole rows, so a
// tile keeps its column as the page moves. An album of thousands stays a
// page of a few hundred nodes: each photo taken sends the page again, and
// the Shell cuts a page at ui.MaxScreenNodes nodes, which left the older
// ones out of reach.
const (
	gridColumns = 3
	gridPage    = 40 * gridColumns
	gridAhead   = 10 * gridColumns
	gridWindow  = 3 * gridPage
)

// items: photos and videos together, newest first.
func (g *gallery) items() []ui.MediaItem {
	all := append(append([]ui.MediaItem(nil), g.photos...), g.videos...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].At > all[j].At })
	return all
}

// list is a grid as a phone's gallery shows it: the picture fills the
// cell; the title is for screens that cannot draw it.
func (g *gallery) list() ui.Screen {
	all := g.items()
	s := ui.Screen{ID: "list", Title: tr.T("Pictures (%d)", len(all)), Columns: gridColumns, View: true,
		Actions: []ui.Action{{ID: "refresh", Label: tr.T("Refresh"), Key: "r"}}}
	from, to := g.window(len(all))
	if from > 0 {
		s.Body = append(s.Body, g.line(beforeID(from), tr.T("Newer photos and videos: %d", from), "grid-before"))
	}
	for _, p := range all[from:to] {
		n := ui.Node{Kind: ui.KindItem, Style: ui.StyleTile, ID: p.ID, Title: p.Title, Src: p.ID, Actions: []ui.Action{sdk.Open(tr.T("View"))}}
		if p.Kind == ui.MediaVideo {
			n.Badge = "▶ " + clock(int64(p.LenMS))
		}
		s.Body = append(s.Body, n)
	}
	if to < len(all) {
		s.Body = append(s.Body, g.line(afterID(len(all)-to), tr.T("Older photos and videos: %d", len(all)-to), "grid-after"))
	}
	if len(all) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No photos yet. Take some with the camera, or copy them from a computer into Photos over USB.")))
	}
	return s
}

// line is the grid's line across it before or after the items its page
// carries. OK on it moves the page, until the system says what shows: then
// the page moves as the user scrolls, and a line with the focus would hand
// it on as the page moves (the Shell gives the focus of a node that goes
// to the one that comes to its place), past the items that came in.
func (g *gallery) line(id, text, action string) ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: id, Title: text, Style: ui.StyleDim}
	if !g.told {
		n.Actions = []ui.Action{{ID: action, Label: tr.T("Show them"), Primary: true}}
	}
	return n
}

// beforeID and afterID name the grid's lines by how many they stand for: a
// view of the page before it last moved names other lines.
func beforeID(n int) string { return fmt.Sprintf("before:%d", n) }
func afterID(n int) string  { return fmt.Sprintf("after:%d", n) }

// window is the part of the grid's n items its page carries: its first
// and its end.
func (g *gallery) window(n int) (int, int) {
	to := g.to
	if to == 0 {
		to = gridPage
	}
	to = min(to, n)
	last := max(0, to-1)
	return min(g.from, last-last%gridColumns), to
}

// viewed moves the grid's page on along its items when its end (or its
// start) comes near the screen.
func (g *gallery) viewed(e sdk.ViewEvent) {
	if e.Screen != "list" {
		return
	}
	g.told, g.first = true, e.First
	all := g.items()
	from, to := g.window(len(all))
	at := func(id string) int {
		for i := from; i < to; i++ {
			if all[i].ID == id {
				return i
			}
		}
		return -1
	}
	switch last, first := at(e.Last), at(e.First); {
	case to < len(all) && (e.Last == afterID(len(all)-to) || last >= to-gridAhead):
		g.after(len(all), false)
	case from > 0 && (e.First == beforeID(from) || first >= 0 && first < from+gridAhead):
		g.before(len(all))
	}
}

// after and before move the grid's page gridPage items on, or back, of n.
// By OK on the line after them (keyed) the page grows first, so the focus
// on the line goes to the first item that came in, and the far end goes
// next.
func (g *gallery) after(n int, keyed bool) {
	from, to := g.window(n)
	g.from, g.to = from, min(n, to+gridPage)
	if keyed {
		g.app.Update(g.list())
	}
	if f := max(from, (g.to-gridWindow+gridColumns-1)/gridColumns*gridColumns); f > from || !keyed {
		g.from = f
		g.app.Update(g.list())
	}
}

func (g *gallery) before(n int) {
	from, to := g.window(n)
	g.from = max(0, from-gridPage)
	g.to = min(to, g.from+gridWindow)
	g.app.Update(g.list())
}

// hold moves the grid's page along its n items as the screen going there
// would (after, before), until it carries item i.
func (g *gallery) hold(n, i int) {
	from, to := g.window(n)
	for i >= to {
		to = min(n, to+gridPage)
		from = max(from, (to-gridWindow+gridColumns-1)/gridColumns*gridColumns)
	}
	for i < from {
		from = max(0, from-gridPage)
		to = min(to, from+gridWindow)
	}
	g.from, g.to = from, to
}

// returned: the photo view or the player has closed on the grid. Its
// focus goes to what was on view last, the page moved to carry it, unless
// that is the tile it was opened from, still on the page: the system
// keeps a page's focus by its node through an update, so the page is sent
// as a new one, whose focus the system and the renderer keep in view.
func (g *gallery) returned() {
	shown, opened := g.shown, g.opened
	g.shown, g.opened = "", ""
	if shown == "" || g.app.Top() != "list" {
		return
	}
	all := g.items()
	i := slices.IndexFunc(all, func(p ui.MediaItem) bool { return p.ID == shown })
	if from, to := g.window(len(all)); i < 0 || shown == opened && i >= from && i < to {
		return
	}
	g.hold(len(all), i)
	s := g.list()
	s.Focus = shown
	g.app.Replace(s)
}

// gone takes item id, which the user deleted, off the grid until the next
// load reads the library. On view, it leaves the grid's focus to the item
// after it (before it, for the last), as the system gives the focus of a
// node that goes to the one that comes to its place.
func (g *gallery) gone(id string) {
	all := g.items()
	i := slices.IndexFunc(all, func(p ui.MediaItem) bool { return p.ID == id })
	if i < 0 {
		return
	}
	if g.shown == id {
		g.shown = ""
		if i+1 < len(all) {
			g.shown = all[i+1].ID
		} else if i > 0 {
			g.shown = all[i-1].ID
		}
	}
	// Copies: a load under way may share the lists' arrays.
	is := func(p ui.MediaItem) bool { return p.ID == id }
	g.photos = slices.DeleteFunc(slices.Clone(g.photos), is)
	g.videos = slices.DeleteFunc(slices.Clone(g.videos), is)
	g.opened = ""
}

// deleted: item id, on view, has been deleted. The photo view goes on to
// the photo that came to its place (the one before, for the last), as
// Android's and iOS' galleries do; the player, and the photo view with no
// photo left, go back to the grid.
func (g *gallery) deleted(id string) {
	i := g.photo(id)
	g.gone(id)
	if i < 0 || len(g.photos) == 0 {
		g.app.Pop()
		return
	}
	g.show(min(i, len(g.photos)-1), false)
}

func (g *gallery) photo(id string) int {
	for i, p := range g.photos {
		if p.ID == id {
			return i
		}
	}
	return -1
}

func (g *gallery) find(id string) *ui.MediaItem {
	for _, p := range g.items() {
		if p.ID == id {
			return &p
		}
	}
	return nil
}

// view shows photo i; ← → go through the photos, round. Deleting asks
// through the system (media.delete), so no confirmation of the app's own
// here.
func (g *gallery) view(i int) ui.Screen {
	p := g.photos[i]
	img := ui.Node{Kind: ui.KindImage, Src: p.ID, Rows: 14, Turn: g.turn}
	if k := len(g.photos); k > 1 {
		img.Prev, img.Next = g.photos[(i+k-1)%k].ID, g.photos[(i+1)%k].ID
	}
	return ui.Screen{ID: "view:" + p.ID, Title: fmt.Sprintf("%s · %d/%d", p.Title, i+1, len(g.photos)), Right: "delete", Layout: ui.LayoutCenter,
		Actions: []ui.Action{
			{ID: "prev", Label: tr.T("Previous"), Key: "left"},
			{ID: "next", Label: tr.T("Next"), Key: "right"},
			{ID: "wallpaper", Label: tr.T("Set as wallpaper"), Key: "w"},
			{ID: "info", Label: tr.T("Details"), Key: "i"},
			{ID: "share", Label: tr.T("Share"), Key: "s"},
			{ID: "delete", Label: tr.T("Delete"), Key: "d"},
		},
		Body: []ui.Node{img}}
}

// show puts photo i on view, on a new page or in place of the one there.
func (g *gallery) show(i int, push bool) {
	g.viewing = g.photos[i].ID
	g.shown = g.viewing
	if push {
		g.app.Push(g.view(i))
	} else {
		g.app.Replace(g.view(i))
	}
	g.follow()
}

// follow watches the orientation while a photo is on view. A phone
// without an accelerometer, or a system before level 2, refuses: the
// photo stays as it is.
func (g *gallery) follow() {
	if g.watching {
		return
	}
	g.watching = true
	var st ui.OrientationState
	g.app.Go(ui.CapOrientationWatch, nil, &st, func(err error) {
		if err != nil {
			g.watching = false
			return
		}
		g.orient(st)
	})
}

// unfollow ends the watch as the photo's page goes.
func (g *gallery) unfollow() {
	g.viewing, g.turn = "", 0
	if g.watching {
		g.watching = false
		g.app.Go(ui.CapOrientationStop, nil, nil, nil)
	}
}

// orient turns the photo on view as the phone was last held upright:
// lying flat keeps it as it was. Its page is updated where it is, under
// its details if they are on top.
func (g *gallery) orient(st ui.OrientationState) {
	turn := ui.OrientationTurn(st.Upright)
	if !g.watching || turn == g.turn {
		return
	}
	g.turn = turn
	if i := g.photo(g.viewing); i >= 0 {
		g.app.Update(g.view(i))
	}
}

func (g *gallery) event(name, value string) {
	var st ui.OrientationState
	if name == ui.EventOrientation && json.Unmarshal([]byte(value), &st) == nil {
		g.orient(st)
	}
}

// play is the player of video id: OK pauses and plays, ← → step 5 s, the
// digits 0–9 go to 0–90% (a tap on the bar is the digit where it is).
func (g *gallery) play(id string) ui.Screen {
	v := g.find(id)
	title := ""
	if v != nil {
		title = v.Title
	}
	g.mu.Lock()
	st := g.video
	g.mu.Unlock()
	toggle := ui.Action{ID: "toggle", Label: tr.T("Pause"), Primary: true}
	status := tr.T("Opening…")
	switch st.State {
	case ui.PlayPaused:
		toggle.Label, status = tr.T("Play"), tr.T("Paused")
	case ui.PlayEnded:
		toggle.Label, status = tr.T("Replay"), tr.T("Finished")
	case ui.PlayFailed:
		toggle.Label, status = tr.T("Replay"), tr.T("Cannot play: %s", st.Error)
	case ui.PlayPlaying:
		status = tr.T("Playing")
	}
	frac := 0.0
	if st.DurMS > 0 {
		frac = float64(st.PosMS) / float64(st.DurMS)
	}
	acts := []ui.Action{{ID: "info", Label: tr.T("Details"), Key: "i"}, {ID: "delete", Label: tr.T("Delete"), Key: "d"}}
	for d := range 10 {
		acts = append(acts, ui.Action{ID: fmt.Sprintf("jump%d", d), Label: tr.T("Go to %d%%", d*10), Key: fmt.Sprint(d), Hidden: true})
	}
	return ui.Screen{ID: "play:" + id, Title: title, Right: "delete", Layout: ui.LayoutCenter, Actions: acts,
		Body: []ui.Node{
			{Kind: ui.KindMedia, ID: "video", Stream: st.Stream, Rows: 10, A11yLabel: status, Actions: []ui.Action{toggle,
				{ID: "back5", Label: tr.T("Back 5 s"), Key: "left"}, {ID: "fwd5", Label: tr.T("Forward 5 s"), Key: "right"}}},
			sdk.Progress(clock(st.PosMS)+" / "+clock(st.DurMS), frac, status),
		}}
}

// jumpTo is digit d's place in a video of dur ms: d tenths in, short of
// the end.
func jumpTo(d int, dur int64) int64 {
	return max(0, min(dur-500, dur*int64(max(0, min(9, d)))/10))
}

// load reads the photos and the videos page by page: the first page of
// each, then the grid goes to show, then the photos' other pages and the
// videos'. A load asked for while one runs is not started: the pages that
// one still reads come after. While the gallery is empty each page shows
// as it comes, until the grid's first page is full; what is there stays
// until the new lists are whole.
func (g *gallery) load(show func(ui.Screen)) {
	if g.loading {
		return
	}
	g.loading = true
	every := len(g.photos)+len(g.videos) == 0
	photos, videos := &pager{app: g.app, kind: ui.MediaImage}, &pager{app: g.app, kind: ui.MediaVideo}
	take := func(show func(ui.Screen)) {
		if photos.done && videos.done || every && !photos.restarted && !videos.restarted && len(g.photos)+len(g.videos) < gridPage {
			was := g.newest()
			g.photos, g.videos = photos.items, videos.items
			g.put(was, show)
		}
	}
	var next func()
	next = func() {
		pg := photos
		if pg.done {
			pg = videos
		}
		if pg.done {
			g.loading = false
			return
		}
		pg.more(func(error) {
			take(g.app.Update)
			next()
		})
	}
	photos.more(func(err error) {
		if err != nil {
			g.app.Toast(tr.T("Cannot read the photo library: %s", sdk.Reason(err)))
		}
		videos.more(func(error) {
			take(show)
			next()
		})
	})
}

// put sends the grid with the items a load read, was the newest before.
// Through an update the system keeps the first node that showed of a page
// with View where it was, at its top too (22-developer-api.md §2): items
// newer than the first of a grid that showed its top (photos taken with
// the camera while the gallery was behind it) would be above the screen.
// The grid goes as a new page then, its focus on the newest, which the
// system keeps in view; under the photo view or the player, it goes so as
// they close (returned).
func (g *gallery) put(was string, show func(ui.Screen)) {
	s, now := g.list(), g.newest()
	switch {
	case was == "" || now == "" || now == was || g.from > 0 || g.first != was:
		show(s)
	case g.app.Top() != "list":
		g.opened = ""
		show(s)
	default:
		s.Focus = now
		g.app.Replace(s)
	}
}

// newest is the ID of the grid's first item (items), without sorting them
// all ("" with none).
func (g *gallery) newest() string {
	var top *ui.MediaItem
	for _, l := range [][]ui.MediaItem{g.photos, g.videos} {
		for i := range l {
			if top == nil || l[i].At > top.At {
				top = &l[i]
			}
		}
	}
	if top == nil {
		return ""
	}
	return top.ID
}

// control sends op to the player. A press shows at once, and the answer
// to the latest press has the last word (refused, the player's state
// shows again); an answer to what was sent before it is not shown.
func (g *gallery) control(op string, atMS int64) {
	g.mu.Lock()
	player, media := g.video.Player, g.media
	if player != "" && op != ui.OpState {
		g.pressed++
		switch op {
		case ui.OpPause:
			g.video.State = ui.PlayPaused
		case ui.OpResume:
			g.video.State = ui.PlayPlaying
		case ui.OpSeek:
			g.video.PosMS = atMS
		}
	}
	pressed := g.pressed
	g.mu.Unlock()
	if player == "" {
		return
	}
	if op != ui.OpState {
		g.app.Update(g.play(media))
	}
	var st ui.VideoState
	g.app.Go(ui.CapVideoControl, ui.VideoArgs{Player: player, Op: op, AtMS: atMS}, &st, func(err error) {
		if err != nil {
			if op != ui.OpState {
				g.app.Toast(tr.T("Cannot play: %s", sdk.Reason(err)))
				g.control(ui.OpState, 0)
			}
			return
		}
		g.mu.Lock()
		if g.video.Player != player || pressed != g.pressed {
			g.mu.Unlock()
			return
		}
		g.video = st
		g.mu.Unlock()
		g.app.Update(g.play(media))
	})
}

func (g *gallery) startVideo(id string) {
	g.mu.Lock()
	g.video, g.media = ui.VideoState{}, id
	g.mu.Unlock()
	g.shown = id
	g.app.Push(g.play(id))
	g.open(id)
}

// open asks for a player of video id for the page on screen. Refused, the
// page says why instead of opening, and OK asks again (toggle).
func (g *gallery) open(id string) {
	var st ui.VideoState
	g.app.Go(ui.CapVideoOpen, ui.VideoArgs{Media: id}, &st, func(err error) {
		if err != nil {
			g.app.Toast(tr.T("Cannot play: %s", sdk.Reason(err)))
			st = ui.VideoState{State: ui.PlayFailed, Error: sdk.Reason(err)}
		}
		g.mu.Lock()
		stale := g.media != id
		if !stale {
			g.video = st
		}
		g.mu.Unlock()
		if stale {
			if err == nil {
				g.app.Go(ui.CapVideoControl, ui.VideoArgs{Player: st.Player, Op: ui.OpClose}, nil, func(error) {})
			}
			return
		}
		g.app.Update(g.play(id))
	})
}

// toggle is OK on the player.
func (g *gallery) toggle() {
	g.mu.Lock()
	st, id := g.video, g.media
	g.mu.Unlock()
	switch {
	case st.State == ui.PlayPlaying:
		g.control(ui.OpPause, 0)
	case st.State == ui.PlayPaused:
		g.control(ui.OpResume, 0)
	case st.State == ui.PlayFailed && st.Player == "" && id != "":
		g.mu.Lock()
		g.video = ui.VideoState{}
		g.mu.Unlock()
		g.app.Update(g.play(id))
		g.open(id)
	case st.State == ui.PlayEnded || st.State == ui.PlayFailed:
		g.control(ui.OpSeek, 0)
	}
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	g := &gallery{app: app}
	app.OnStart = func(string) { g.load(app.Reset) }
	app.OnLifecycle = func(state string) {
		if state == ui.StateForeground {
			g.load(app.Update)
		}
	}
	// The progress of the video on screen.
	go func() {
		for range time.Tick(500 * time.Millisecond) {
			app.Post(func() {
				g.mu.Lock()
				playing := g.video.Player != "" && g.video.State == ui.PlayPlaying
				g.mu.Unlock()
				if playing {
					g.control(ui.OpState, 0)
				}
			})
		}
	}()
	app.OnEvent = g.event
	app.OnView = g.viewed
	app.OnPopped = func(screen string) {
		if strings.HasPrefix(screen, "view:") || strings.HasPrefix(screen, "play:") {
			g.returned()
		}
		if strings.HasPrefix(screen, "view:") {
			g.unfollow()
		}
		if !strings.HasPrefix(screen, "play:") {
			return
		}
		g.mu.Lock()
		player := g.video.Player
		g.video, g.media = ui.VideoState{}, ""
		g.mu.Unlock()
		if player != "" {
			app.Go(ui.CapVideoControl, ui.VideoArgs{Player: player, Op: ui.OpClose}, nil, func(error) {})
		}
	}
	app.OnAction = func(e sdk.ActionEvent) {
		id := strings.TrimPrefix(strings.TrimPrefix(e.Screen, "view:"), "play:")
		switch {
		case e.Action == "refresh":
			g.load(app.Update)
		case e.Action == "grid-after":
			g.after(len(g.items()), true)
		case e.Action == "grid-before":
			g.before(len(g.items()))
		case e.Action == "toggle":
			g.toggle()
		case e.Action == "back5" || e.Action == "fwd5":
			g.mu.Lock()
			pos, dur := g.video.PosMS, g.video.DurMS
			g.mu.Unlock()
			step := int64(5000)
			if e.Action == "back5" {
				step = -step
			}
			g.control(ui.OpSeek, max(0, min(dur-500, pos+step)))
		case strings.HasPrefix(e.Action, "jump"):
			var d int
			g.mu.Lock()
			dur := g.video.DurMS
			g.mu.Unlock()
			if _, err := fmt.Sscanf(e.Action, "jump%d", &d); err == nil && dur > 0 {
				g.control(ui.OpSeek, jumpTo(d, dur))
			}
		case e.Action == "prev" || e.Action == "next":
			if i := g.photo(id); i >= 0 && len(g.photos) > 1 {
				step := 1
				if e.Action == "prev" {
					step = len(g.photos) - 1
				}
				g.show((i+step)%len(g.photos), false)
			}
		case e.Action == "info":
			if p := g.find(id); p != nil {
				field := func(k, v string) ui.Node { return ui.Node{Kind: ui.KindItem, Title: k, Subtitle: v} }
				body := []ui.Node{
					field(tr.T("Name"), p.Title),
					field(tr.T("Dimensions"), fmt.Sprintf("%d×%d", p.W, p.H)),
					field(tr.T("Format"), p.Mime),
					field(tr.T("Size"), fmt.Sprintf("%d KB", (p.Size+1023)/1024)),
					field(tr.T("Time"), time.Unix(p.At, 0).In(sdk.Zone()).Format("2006-01-02 15:04")),
				}
				if p.Kind == ui.MediaVideo {
					body = append(body[:2], append([]ui.Node{field(tr.T("Duration"), clock(int64(p.LenMS)))}, body[2:]...)...)
				}
				app.Push(ui.Screen{ID: "info:" + p.ID, Title: tr.T("Details"), Body: body})
			}
		case e.Action == "wallpaper":
			app.Push(ui.Screen{ID: "wallpaper:" + id, Title: tr.T("Set as wallpaper"), Body: []ui.Node{
				{Kind: ui.KindItem, ID: ui.WallpaperBoth, Title: tr.T("Standby and lock screen"), Actions: []ui.Action{sdk.Open(tr.T("Set"))}},
				{Kind: ui.KindItem, ID: ui.WallpaperIdle, Title: tr.T("Standby screen only"), Actions: []ui.Action{sdk.Open(tr.T("Set"))}},
				{Kind: ui.KindItem, ID: ui.WallpaperLock, Title: tr.T("Lock screen only"), Subtitle: tr.T("Shown when the keys are locked"), Actions: []ui.Action{sdk.Open(tr.T("Set"))}},
			}})
		case e.Action == ui.ActionOpen && strings.HasPrefix(e.Screen, "wallpaper:"):
			g.setWallpaper(strings.TrimPrefix(e.Screen, "wallpaper:"), e.Node)
		case e.Action == "share":
			app.Go(ui.CapShareOpen, ui.ShareArgs{Kind: ui.MediaImage, Media: id}, nil, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					app.Toast(tr.T("Cannot share: %s", sdk.Reason(err)))
				}
			})
		case e.Action == "delete":
			app.Go(ui.CapMediaDelete, ui.MediaArgs{ID: id}, nil, func(err error) {
				if err != nil {
					if !ui.Cancelled(err) {
						app.Toast(tr.T("Delete failed: %s", sdk.Reason(err)))
					}
					return
				}
				g.deleted(id)
				app.Toast(tr.T("Deleted"))
				g.load(app.Update)
			})
		case e.Action == ui.ActionOpen:
			if e.Screen == "list" {
				g.opened = e.Node
			}
			if p := g.find(e.Node); p != nil && p.Kind == ui.MediaVideo {
				g.startVideo(p.ID)
			} else if i := g.photo(e.Node); i >= 0 {
				g.show(i, true)
			}
		}
	}
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// setWallpaper has the system make photo id the wallpaper of target; its
// page goes once the system has. One not kept for want of space has the
// system say so (its dialog, else its sentence; why, where it cannot).
func (g *gallery) setWallpaper(id, target string) {
	g.app.Go(ui.CapWallpaperSet, ui.WallpaperArgs{Media: id, Target: target}, nil, func(err error) {
		if err == nil {
			g.app.Pop()
			return
		}
		why := tr.T("Cannot set as wallpaper: %s", sdk.Reason(err))
		switch {
		case ui.Cancelled(err):
		case !sdk.StorageFull(err):
			g.app.Toast(why)
		default:
			told, e := g.app.TellStorageFull()
			switch {
			case e != nil:
				g.app.Toast(why)
			case !told.Shown:
				g.app.Toast(told.Text)
			}
		}
	})
}
