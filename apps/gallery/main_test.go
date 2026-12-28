package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/kario-os/kario/i18n/i18ntest"
	"github.com/kario-os/kario/ui"
)

// A photo names the ones ← and → put in its place, round the ends, so a
// finger dragging it brings them in beside it; a photo alone names none.
func TestPhotoNamesTheOnesBeside(t *testing.T) {
	g := &gallery{photos: []ui.MediaItem{{ID: "p1"}, {ID: "p2"}, {ID: "p3"}}}
	for i, want := range [][2]string{{"p3", "p2"}, {"p1", "p3"}, {"p2", "p1"}} {
		n := g.view(i).Body[0]
		if n.Prev != want[0] || n.Next != want[1] {
			t.Errorf("photo %d: beside %q and %q, want %q and %q", i+1, n.Prev, n.Next, want[0], want[1])
		}
	}
	g.photos = g.photos[:1]
	if n := g.view(0).Body[0]; n.Prev != "" || n.Next != "" {
		t.Errorf("a photo alone: beside %q and %q", n.Prev, n.Next)
	}
}

// An empty gallery says where photos come from: the camera, or a computer
// copying into Photos.
func TestEmptyGallerySaysHowToFillIt(t *testing.T) {
	i18ntest.SetLang(t, "en")
	s := (&gallery{}).list()
	if len(s.Body) != 1 || !strings.Contains(s.Body[0].Text, "camera") || !strings.Contains(s.Body[0].Text, "Photos over USB") {
		t.Fatalf("empty gallery: %+v", s.Body)
	}
}

// The screen reader says the player's state, as the line under it shows it.
func TestPlayerSaysItsState(t *testing.T) {
	g := &gallery{videos: []ui.MediaItem{{ID: "v1", Kind: ui.MediaVideo, Title: "Clip"}}}
	g.video.State = ui.PlayPaused
	n := g.play("v1").Body[0]
	if n.Kind != ui.KindMedia || n.A11yLabel != tr.T("Paused") {
		t.Fatalf("the video says %q", n.A11yLabel)
	}
}

// The player binds the digits, each to its tenth of the video, as page
// actions that are not shown (a tap on the bar presses them); 9 is short
// of the end, so it does not just finish.
func TestPlayerDigitsSeek(t *testing.T) {
	g := &gallery{videos: []ui.MediaItem{{ID: "v1", Kind: ui.MediaVideo, Title: "Clip"}}}
	s := g.play("v1")
	keys := map[string]string{}
	for _, a := range s.Actions {
		if a.Key != "" {
			keys[a.Key] = a.ID
		}
		if a.ID == "jump3" && !a.Hidden {
			t.Error("the digits are in the menu")
		}
	}
	for d := range 10 {
		if got, want := keys[fmt.Sprint(d)], fmt.Sprintf("jump%d", d); got != want {
			t.Errorf("key %d: %q, want %q", d, got, want)
		}
	}
	for _, c := range []struct {
		d       int
		dur, at int64
	}{{0, 60000, 0}, {4, 60000, 24000}, {9, 60000, 54000}, {9, 2000, 1500}, {12, 60000, 54000}, {-1, 60000, 0}, {5, 0, 0}} {
		if got := jumpTo(c.d, c.dur); got != c.at {
			t.Errorf("jumpTo(%d, %d) = %d, want %d", c.d, c.dur, got, c.at)
		}
	}
}
