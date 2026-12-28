package main

import (
	"slices"
	"sort"
	"testing"

	"github.com/kario-os/kario/ui"
)

// settle waits until the app has handled what the test sent it before: it
// answers a ping after them, on the loop that runs its handlers.
func (s *libShell) settle() {
	s.t.Helper()
	s.mu.Lock()
	s.pong = false
	s.mu.Unlock()
	_ = s.shell.Send(ui.Msg{T: ui.MsgPing, Value: "settle"})
	s.until("an answer to a ping", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.pong
	})
}

// back is the system's Back on the app's top page: the page goes, and the
// app is told.
func (s *libShell) back() {
	s.t.Helper()
	top := s.pop()
	if top == "" {
		s.t.Fatal("Back on the app's first page")
	}
	_ = s.shell.Send(ui.Msg{T: ui.MsgPopped, ScreenID: top})
	s.settle()
}

// open opens item i of the grid, all its items in order, as the user
// does: the focus moved onto its tile, which the grid's page carries, then
// the tile opened; it waits for page (the photo view or the player).
func (s *libShell) open(all []ui.MediaItem, i int, page string) {
	s.t.Helper()
	s.mu.Lock()
	at := slices.IndexFunc(s.screens["list"].Body, func(n ui.Node) bool { return n.ID == all[i].ID })
	if at >= 0 {
		s.focus["list"], s.focusAt["list"] = all[i].ID, at
	}
	s.mu.Unlock()
	if at < 0 {
		s.t.Fatalf("item %d (%s) is not on the grid's page to open", i, all[i].ID)
	}
	s.answer(page, 1, ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: all[i].ID, Action: ui.ActionOpen})
}

// walk opens item i of the grid, all its items in order, and steps k
// photos on with → (back with ←, k < 0).
func (s *libShell) walk(all []ui.MediaItem, i, k int) {
	s.t.Helper()
	page := func(i int) string { return "view:" + all[i].ID }
	s.open(all, i, page(i))
	step, act := 1, "next"
	if k < 0 {
		step, act, k = len(all)-1, "prev", -k
	}
	for range k {
		j := (i + step) % len(all)
		s.answer(page(j), 1, ui.Msg{T: ui.MsgAction, ScreenID: page(i), Action: act})
		i = j
	}
}

// focusedOn checks the system has the grid on top again with the focus on
// item i's tile, which the grid's page carries; it returns the page.
func (s *libShell) focusedOn(all []ui.MediaItem, i int) ui.Screen {
	s.t.Helper()
	s.mu.Lock()
	top, focus := s.stack[len(s.stack)-1], s.focus["list"]
	s.mu.Unlock()
	grid, _ := s.screen("list")
	from, to := rows(s.t, grid, all)
	if top != "list" || focus != all[i].ID || i < from || i >= to {
		s.t.Fatalf("back on %s, the focus on %s, items %d to %d on the grid's page; want the grid, the focus on %s (item %d)", top, focus, from, to, all[i].ID, i)
	}
	return grid
}

// sentAnew checks the grid's k-th page sent (from 0) was a new page whose
// focus is item i's tile: the system's focus goes there and is kept in
// view (an update keeps it on its node), and none of the rows that showed
// is anchored in its place (an update's anchor).
func (s *libShell) sentAnew(k int, all []ui.MediaItem, i int) {
	s.t.Helper()
	if n := s.count("list"); n <= k {
		s.t.Fatalf("the grid sent %d times, not a %dth", n, k+1)
	}
	s.mu.Lock()
	as := s.sentAs["list"][k]
	s.mu.Unlock()
	if grid := s.sentAt("list", k); as != ui.MsgReplace || grid.Focus != all[i].ID {
		s.t.Fatalf("the grid sent by %s naming %q its focus, not by %s naming %s", as, grid.Focus, ui.MsgReplace, all[i].ID)
	}
}

// reread waits for the grid as the load after a delete sends it, without
// item id.
func (s *libShell) reread(id string) {
	s.t.Helper()
	s.until("the grid read again without "+id, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		h, as := s.history["list"], s.sentAs["list"]
		return as[len(as)-1] == ui.MsgUpdate && !slices.ContainsFunc(h[len(h)-1].Body, func(n ui.Node) bool { return n.ID == id })
	})
}

// Back from the photo view puts the grid's focus on the photo last shown,
// as Android's and iOS' galleries do, not on the one it was opened at:
// opened at the 10th of 3000 and stepped twenty on with →, it is on the
// 30th's tile, which the page carries, the page sent anew naming it.
// Back with the one it was opened at on view sends nothing: the focus is
// on it still, and the page stays where it showed.
func TestBackGoesToTheLastPhoto(t *testing.T) {
	s, photos, _ := bigGallery(t, 3000)
	s.walk(photos, 9, 20)
	sent := s.count("list")
	s.back()
	s.focusedOn(photos, 29)
	s.sentAnew(sent, photos, 29)
	sent = s.count("list")
	s.walk(photos, 29, 1)
	s.answer("view:"+photos[29].ID, 1, ui.Msg{T: ui.MsgAction, ScreenID: "view:" + photos[30].ID, Action: "prev"})
	s.back()
	s.focusedOn(photos, 29)
	if n := s.count("list"); n != sent {
		t.Fatalf("back on the photo opened: the grid sent %d more times", n-sent)
	}
}

// Stepped past the photos the grid's page carries, Back moves the page
// as the screen going there would (whole rows, gridWindow at most) until
// it carries the photo last shown: → past the last of the first page;
// ← from the newest round to the oldest, the page at the album's end;
// → from the oldest round to the newest, back at its start.
func TestBackMovesThePageToTheLastPhoto(t *testing.T) {
	s, photos, _ := bigGallery(t, 3000)
	for _, c := range []struct{ open, k, at, from, to int }{
		{gridPage - 1, 5, gridPage + 4, 0, 2 * gridPage},
		{0, -1, 2999, 3000 - gridWindow, 3000},
		{2999, 1, 0, 0, gridWindow},
	} {
		s.walk(photos, c.open, c.k)
		sent := s.count("list")
		s.back()
		grid := s.focusedOn(photos, c.at)
		s.sentAnew(sent, photos, c.at)
		if from, to := rows(t, grid, photos); from != c.from || to != c.to {
			t.Fatalf("opened at %d, %d steps: items %d to %d on the page, not %d to %d", c.open, c.k, from, to, c.from, c.to)
		}
	}
}

// A photo deleted from the view leaves the grid's focus to the tile after
// it, the photo the view goes on to, as the system gives the focus of a
// node that goes to the one that comes to its place: opened at the 10th
// and stepped twenty on, the 30th deleted, Back puts the focus on the
// 31st. The album's last leaves it to the one before. A video deleted from
// its player (Delete goes back to the grid) leaves it to the tile after the
// video; Back from the player with none deleted leaves the focus on the
// video's tile.
func TestDeleteLeavesTheFocusAfterIt(t *testing.T) {
	del := func(s *libShell, page, next string) {
		s.t.Helper()
		s.answer(next, 1, ui.Msg{T: ui.MsgAction, ScreenID: page, Action: "delete"})
	}
	t.Run("photo", func(t *testing.T) {
		s, photos, _ := bigGallery(t, 3000)
		s.walk(photos, 9, 20)
		del(s, "view:"+photos[29].ID, "view:"+photos[30].ID)
		s.reread(photos[29].ID)
		sent := s.count("list")
		s.back()
		left := slices.Delete(slices.Clone(photos), 29, 30)
		s.sentAnew(sent, left, 29)
		s.focusedOn(left, 29)
	})
	t.Run("last photo", func(t *testing.T) {
		s, photos, _ := bigGallery(t, 5)
		s.walk(photos, 4, 0)
		del(s, "view:"+photos[4].ID, "view:"+photos[3].ID)
		s.reread(photos[4].ID)
		s.back()
		s.focusedOn(photos[:4], 3)
	})
	t.Run("video", func(t *testing.T) {
		photos, videos := bigAlbum(30), clips(3)
		all := append(append([]ui.MediaItem{}, photos...), videos...)
		sort.SliceStable(all, func(i, j int) bool { return all[i].At > all[j].At })
		s := newLibShell(t, photos, videos)
		s.start()
		s.until("the album in the grid", func() bool {
			grid, ok := s.screen("list")
			return ok && grid.Title == tr.T("Pictures (%d)", len(all))
		})
		v := slices.IndexFunc(all, func(it ui.MediaItem) bool { return it.Kind == ui.MediaVideo })
		s.open(all, v, "play:"+all[v].ID)
		sent := s.count("list")
		s.back()
		s.focusedOn(all, v)
		if n := s.count("list"); n != sent {
			t.Fatalf("back from the player: the grid sent %d more times", n-sent)
		}
		s.open(all, v, "play:"+all[v].ID)
		del(s, "play:"+all[v].ID, "list")
		s.reread(all[v].ID)
		s.focusedOn(slices.Delete(slices.Clone(all), v, v+1), v)
	})
}
