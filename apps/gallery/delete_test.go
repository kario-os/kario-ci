package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/kario-os/kario/ui"
)

// stacked is the system's stack of the app's pages.
func (s *libShell) stacked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.stack)
}

// Delete in the photo view, once the system has confirmed it, goes on to
// the photo that came to its place, as Android's and iOS' galleries do:
// the page is replaced, not pushed, its title counting the photos left.
// The album's last goes on to the one before; the only photo goes back to
// the grid, which reads the album again.
func TestDeleteGoesOnToTheNextPhoto(t *testing.T) {
	for _, c := range []struct {
		name  string
		n, at int
		// on: the photo on view after, of those left (-1: the grid).
		on int
	}{
		{"middle", 5, 2, 2},
		{"last", 5, 4, 3},
		{"only", 1, 0, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, photos, _ := bigGallery(t, c.n)
			s.walk(photos, c.at, 0)
			left := slices.Delete(slices.Clone(photos), c.at, c.at+1)
			page, want := "list", []string{"list"}
			if c.on >= 0 {
				page = "view:" + left[c.on].ID
				want = append(want, page)
			}
			got := s.answer(page, 1, ui.Msg{T: ui.MsgAction, ScreenID: "view:" + photos[c.at].ID, Action: "delete"})
			if st := s.stacked(); !slices.Equal(st, want) {
				t.Fatalf("photo %d of %d deleted: the system holds %v, want %v", c.at+1, c.n, st, want)
			}
			s.reread(photos[c.at].ID)
			if c.on < 0 {
				if grid, _ := s.screen("list"); grid.Title != tr.T("Pictures (%d)", 0) {
					t.Fatalf("the grid says %q", grid.Title)
				}
				return
			}
			if title := fmt.Sprintf("%s · %d/%d", left[c.on].Title, c.on+1, len(left)); got.Title != title {
				t.Fatalf("the photo view says %q, want %q", got.Title, title)
			}
			if st := s.stacked(); !slices.Equal(st, want) {
				t.Fatalf("the album read again: the system holds %v, want %v", st, want)
			}
		})
	}
}

// The user saying no to the system's confirmation leaves the photo view
// as it is: nothing sent, nothing read again.
func TestDeclinedDeleteKeepsThePhoto(t *testing.T) {
	s, photos, _ := bigGallery(t, 5)
	s.walk(photos, 2, 0)
	page := "view:" + photos[2].ID
	views, grids, reads := s.count(page), s.count("list"), s.offsets(ui.MediaImage)
	s.mu.Lock()
	s.declined = ui.ErrCancelled
	s.mu.Unlock()
	_ = s.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: page, Action: "delete"})
	s.until("the delete answered", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.deletes == 1
	})
	s.settle()
	if st := s.stacked(); !slices.Equal(st, []string{"list", page}) {
		t.Fatalf("the system holds %v, want the grid and %s", st, page)
	}
	if v, g, r := s.count(page), s.count("list"), s.offsets(ui.MediaImage); v != views || g != grids || r != reads {
		t.Fatalf("the photo view sent %d more times, the grid %d, the album read at %v (before %v)", v-views, g-grids, r, reads)
	}
}
