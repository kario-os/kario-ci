package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// count is how many times the app has sent page id.
func (s *libShell) count(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.history[id])
}

// sentAt is page id as the app sent it the i-th time.
func (s *libShell) sentAt(id string, i int) ui.Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.history[id][i]
}

// answer sends m and waits for page id to be sent k more times; it returns
// the first of them.
func (s *libShell) answer(id string, k int, m ui.Msg) ui.Screen {
	s.t.Helper()
	n := s.count(id)
	_ = s.shell.Send(m)
	s.until(fmt.Sprintf("page %s sent %d more times", id, k), func() bool { return s.count(id) >= n+k })
	return s.sentAt(id, n)
}

// view tells the app which nodes of its grid show, and returns the grid it
// sends for it.
func (s *libShell) view(first, last string) ui.Screen {
	s.t.Helper()
	v, _ := json.Marshal(ui.ViewState{Screen: "list", First: first, Last: last})
	return s.answer("list", 1, ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)})
}

// shows tells the app which nodes of its grid show where that moves
// nothing, and waits until it has heard.
func (s *libShell) shows(first, last string) {
	s.t.Helper()
	v, _ := json.Marshal(ui.ViewState{Screen: "list", First: first, Last: last})
	_ = s.shell.Send(ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: string(v)})
	s.settle()
}

// away has another app in front while n photos are taken (put in the
// library, newer than all), then the gallery back; it waits for the grid
// sent again and returns the library's items, newest first.
func (s *libShell) away(n int) []ui.MediaItem {
	s.t.Helper()
	_ = s.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
	s.settle()
	taken := make([]ui.MediaItem, n)
	for i := range taken {
		taken[i] = ui.MediaItem{ID: fmt.Sprintf("media:new%d", n-i), Kind: ui.MediaImage, W: 4000, H: 3000, Mime: "image/jpeg",
			Title: fmt.Sprintf("IMG_new%d", n-i), At: base + int64(n-i)*60}
	}
	s.mu.Lock()
	s.libs[ui.MediaImage] = append(taken, s.libs[ui.MediaImage]...)
	all := slices.Clone(s.libs[ui.MediaImage])
	s.mu.Unlock()
	s.answer("list", 1, ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground})
	return all
}

// atTop is the tile at the screen's top left as the system shows the grid
// as last sent, the screen at the grid's top before with first the first
// node showing: through an update the system keeps first where it was (a
// page with View, 22-developer-api.md §2), so its row is at the top; a new
// page shows its top.
func (s *libShell) atTop(first string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, as := s.history["list"], s.sentAs["list"]
	grid := h[len(h)-1]
	if i := slices.IndexFunc(grid.Body, func(n ui.Node) bool { return n.ID == first }); as[len(as)-1] == ui.MsgUpdate && i >= 0 {
		return grid.Body[i-i%gridColumns].ID
	}
	return grid.Body[0].ID
}

// Photos taken while the gallery is behind the camera, its grid showing
// its top, are at the top of the screen as it comes back, the focus on the
// newest, so OK opens it. Sent as an update, the grid kept the photo that
// showed first in its place: three taken made a row above the screen,
// reached only by ↑. Under the photo view, the grid shows its top again as
// it closes, the focus on the photo viewed; scrolled down, the grid is
// updated as before, the focus where it was.
func TestPhotosTakenShowAtTheTop(t *testing.T) {
	for _, n := range []int{3, 1} {
		t.Run(fmt.Sprintf("%d taken", n), func(t *testing.T) {
			s, photos, _ := bigGallery(t, 300)
			s.shows(photos[0].ID, photos[14].ID)
			all := s.away(n)
			if top := s.atTop(photos[0].ID); top != all[0].ID {
				t.Fatalf("back with %d taken: %s at the screen's top left, the newest (%s) above it", n, top, all[0].ID)
			}
			s.focusedOn(all, 0)
		})
	}
	t.Run("under the photo view", func(t *testing.T) {
		s, photos, _ := bigGallery(t, 300)
		s.shows(photos[0].ID, photos[14].ID)
		s.open(photos, 0, "view:"+photos[0].ID)
		all := s.away(3)
		s.back()
		if top := s.atTop(photos[0].ID); top != all[0].ID {
			t.Fatalf("back with 3 taken, then Back from the photo: %s at the screen's top left, the newest (%s) above it", top, all[0].ID)
		}
		s.focusedOn(all, 3)
	})
	t.Run("scrolled down", func(t *testing.T) {
		s, photos, _ := bigGallery(t, 300)
		s.shows(photos[30].ID, photos[44].ID)
		s.mu.Lock()
		s.focus["list"], s.focusAt["list"] = photos[33].ID, 33
		s.mu.Unlock()
		sent := s.count("list")
		all := s.away(3)
		s.mu.Lock()
		as := s.sentAs["list"][sent]
		s.mu.Unlock()
		if as != ui.MsgUpdate {
			t.Fatalf("back with 3 taken, scrolled down: the grid sent by %s, not %s", as, ui.MsgUpdate)
		}
		s.focusedOn(all, 36)
	})
}

func nodeIDs(s ui.Screen) []string {
	var out []string
	for _, n := range s.Body {
		if n.ID != "" {
			out = append(out, n.ID)
		}
	}
	return out
}

// bigGallery is the app on an album of n photos, the whole of it read.
func bigGallery(t *testing.T, n int) (*libShell, []ui.MediaItem, ui.Screen) {
	t.Helper()
	photos := bigAlbum(n)
	s := newLibShell(t, photos, nil)
	s.start()
	s.until("the whole album in the grid", func() bool {
		grid, ok := s.screen("list")
		return ok && grid.Title == tr.T("Pictures (%d)", n)
	})
	grid, _ := s.screen("list")
	return s, photos, grid
}

// rows checks the grid carries photos[from:to] in whole rows (a tile keeps
// its column as the page moves) with the lines for those before and after.
func rows(t *testing.T, grid ui.Screen, photos []ui.MediaItem) (int, int) {
	t.Helper()
	from, to := 0, len(photos)
	body := grid.Body
	if len(body) > 0 && strings.HasPrefix(body[0].ID, "before:") {
		fmt.Sscanf(body[0].ID, "before:%d", &from)
		body = body[1:]
	}
	if n := len(body); n > 0 && strings.HasPrefix(body[n-1].ID, "after:") {
		var after int
		fmt.Sscanf(body[n-1].ID, "after:%d", &after)
		to = len(photos) - after
		body = body[:n-1]
	}
	if from%gridColumns != 0 || to-from != len(body) {
		t.Fatalf("%d before, %d tiles, %d after: not whole rows of the album", from, len(body), len(photos)-to)
	}
	for i, n := range body {
		if n.ID != photos[from+i].ID || n.Style != ui.StyleTile {
			t.Fatalf("tile %d of the page is %s, not %s", i, n.ID, photos[from+i].ID)
		}
	}
	return from, to
}

// An album of thousands opens on its newest photos in a page far under
// the Shell's limit (which cut the grid at its thousandth node, the older
// ones out of reach), with a line for the rest. Its end coming on the
// screen brings the next rows in and lets the first go, down to the oldest
// photo; its start coming on the screen brings them back, up to the
// newest. The page holds gridWindow at most, in whole rows.
func TestLargeGridMovesWithTheView(t *testing.T) {
	s, photos, grid := bigGallery(t, 3000)
	ids := nodeIDs(grid)
	if len(grid.Body) > gridPage+1 || !grid.View || ids[0] != photos[0].ID || ids[len(ids)-1] != afterID(3000-gridPage) {
		t.Fatalf("opened: %d nodes, told what shows %v, %v ... %v", len(grid.Body), grid.View, ids[0], ids[len(ids)-1])
	}
	oldest := photos[len(photos)-1].ID
	for range 60 {
		if slices.Contains(ids, oldest) {
			break
		}
		grid = s.view(ids[len(ids)/2], ids[len(ids)-2])
		if ids = nodeIDs(grid); len(grid.Body) > gridWindow+2 {
			t.Fatalf("moving down: %d nodes", len(grid.Body))
		}
		rows(t, grid, photos)
	}
	if from, to := rows(t, grid, photos); from != 3000-gridWindow || to != 3000 {
		t.Fatalf("at the end: photos %d to %d on the page, not %d to 3000", from, to, 3000-gridWindow)
	}
	grid = s.view(ids[0], ids[10])
	if from, to := rows(t, grid, photos); from != 3000-gridWindow-gridPage || to != 3000-gridPage {
		t.Fatalf("its start shown: photos %d to %d, not %d to %d", from, to, 3000-gridWindow-gridPage, 3000-gridPage)
	}
	for range 60 {
		if ids = nodeIDs(grid); ids[0] == photos[0].ID {
			break
		}
		grid = s.view(ids[1], ids[len(ids)/2])
		if len(grid.Body) > gridWindow+2 {
			t.Fatalf("moving up: %d nodes", len(grid.Body))
		}
	}
	if from, _ := rows(t, grid, photos); from != 0 {
		t.Fatalf("moving up: %d photos still before the page", from)
	}
}

// The photo page's ← → go through every photo, not only those the grid's
// page carries: → on its last photo shows the one after it, ← back; ← on
// the newest shows the oldest.
func TestPhotoStepsPastTheGrid(t *testing.T) {
	s, photos, grid := bigGallery(t, 3000)
	last := -1
	for _, n := range grid.Body {
		if n.Style == ui.StyleTile {
			last = slices.IndexFunc(photos, func(p ui.MediaItem) bool { return p.ID == n.ID })
		}
	}
	if last < 0 || last+1 >= len(photos) {
		t.Fatalf("the grid's last photo is %d of %d", last, len(photos))
	}
	title := func(i int) string { return fmt.Sprintf("%s · %d/%d", photos[i].Title, i+1, len(photos)) }
	page := func(i int) string { return "view:" + photos[i].ID }
	if p := s.answer(page(last), 1, ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: photos[last].ID, Action: ui.ActionOpen}); p.Title != title(last) {
		t.Fatalf("opened: %q, not %q", p.Title, title(last))
	}
	if p := s.answer(page(last+1), 1, ui.Msg{T: ui.MsgAction, ScreenID: page(last), Action: "next"}); p.Title != title(last+1) {
		t.Fatalf("→: %q, not %q", p.Title, title(last+1))
	}
	if p := s.answer(page(last), 1, ui.Msg{T: ui.MsgAction, ScreenID: page(last + 1), Action: "prev"}); p.Title != title(last) {
		t.Fatalf("← back: %q, not %q", p.Title, title(last))
	}
	if p := s.answer(page(0), 1, ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: photos[0].ID, Action: ui.ActionOpen}); p.Title != title(0) {
		t.Fatalf("the newest opened: %q, not %q", p.Title, title(0))
	}
	if p := s.answer(page(len(photos)-1), 1, ui.Msg{T: ui.MsgAction, ScreenID: page(0), Action: "prev"}); p.Title != title(len(photos)-1) {
		t.Fatalf("← on the newest: %q, not %q", p.Title, title(len(photos)-1))
	}
}

// For a system that does not say what shows, OK on the grid's lines moves
// its page. After: the page grows first, the first photo that came in
// where the line was (the Shell gives the focus of a node that goes to the
// node that comes to its place), then the far end goes. Before: the
// photos come in under a line for those still before them. Once the
// system says what shows, the lines take no OK: the page moves as the
// user scrolls, and the focus never stops on a line that goes.
func TestGridLinesTakeOKUntilViewed(t *testing.T) {
	s, photos, grid := bigGallery(t, 3000)
	ok := func(n ui.Node) string {
		if p := n.PrimaryAction(); p != nil && n.Focusable() {
			return p.ID
		}
		return ""
	}
	press := func(grid ui.Screen, end, k int) ui.Screen {
		t.Helper()
		line := grid.Body[end]
		return s.answer("list", k, ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: line.ID, Action: ok(line)})
	}
	for k := range 2 {
		end := len(grid.Body) - 1
		if ok(grid.Body[end]) != "grid-after" {
			t.Fatalf("%d pages: the line after them %+v takes no OK", k+1, grid.Body[end])
		}
		grid = press(grid, end, 1)
		if from, to := rows(t, grid, photos); from != 0 || to != (k+2)*gridPage || grid.Body[end].ID != photos[end].ID {
			t.Fatalf("OK after %d pages: photos %d to %d, %s where the line was", k+1, from, to, grid.Body[end].ID)
		}
	}
	end := len(grid.Body) - 1
	grown := press(grid, end, 2)
	if from, to := rows(t, grown, photos); from != 0 || to != gridWindow+gridPage || grown.Body[end].ID != photos[gridWindow].ID {
		t.Fatalf("OK on a whole page, first: photos %d to %d, %s where the line was", from, to, grown.Body[end].ID)
	}
	grid, _ = s.screen("list")
	if from, to := rows(t, grid, photos); from != gridPage || to != gridWindow+gridPage {
		t.Fatalf("OK on a whole page, next: photos %d to %d", from, to)
	}
	if ok(grid.Body[0]) != "grid-before" {
		t.Fatalf("the line before them %+v takes no OK", grid.Body[0])
	}
	grid = press(grid, 0, 1)
	if from, to := rows(t, grid, photos); from != 0 || to != gridWindow {
		t.Fatalf("OK before: photos %d to %d", from, to)
	}
	grid = s.view(photos[gridWindow/2].ID, photos[gridWindow-1].ID)
	if from, to := rows(t, grid, photos); from != gridPage || to != gridWindow+gridPage {
		t.Fatalf("viewed: photos %d to %d", from, to)
	}
	for _, i := range []int{0, len(grid.Body) - 1} {
		if n := grid.Body[i]; ok(n) != "" || n.Focusable() {
			t.Fatalf("viewed: the line %+v takes the focus", n)
		}
	}
}
