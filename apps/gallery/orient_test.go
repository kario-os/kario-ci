package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

func orientation(o, upright string) string {
	raw, _ := json.Marshal(ui.OrientationState{Watching: true, Orientation: o, Upright: upright})
	return string(raw)
}

// A photo on view stays upright as the phone turns: the gallery watches
// the orientation while the photo's page is there and draws the photo
// turned the other way; lying flat keeps it as it was, the next photo
// comes turned as well, and the watch ends with the page.
func TestPhotoFollowsOrientation(t *testing.T) {
	g, shell, msgs := started(t)
	g.app.Post(func() {
		g.photos = []ui.MediaItem{{ID: "p1", Title: "Dusk"}, {ID: "p2", Title: "Dawn"}}
		g.show(0, true)
	})
	if m := next(t, msgs); m.T != ui.MsgPush || m.Screen.Body[0].Turn != 0 {
		t.Fatalf("the photo's page: %+v", m)
	}
	req := next(t, msgs)
	if req.T != ui.MsgReq || req.Cap != ui.CapOrientationWatch {
		t.Fatalf("the watch: %+v", req)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: json.RawMessage(orientation(ui.OrientRightUp, ui.OrientRightUp))})
	if m := next(t, msgs); m.T != ui.MsgUpdate || m.Screen.ID != "view:p1" || m.Screen.Body[0].Turn != 1 {
		t.Fatalf("held right edge up: %+v", m)
	}
	g.app.Post(func() {
		g.event(ui.EventOrientation, orientation(ui.OrientFaceUp, ui.OrientRightUp))
		g.event(ui.EventOrientation, orientation(ui.OrientLeftUp, ui.OrientLeftUp))
	})
	if m := next(t, msgs); m.T != ui.MsgUpdate || m.Screen.Body[0].Turn != 3 {
		t.Fatalf("laid flat, then held left edge up: %+v", m)
	}
	g.app.Post(func() { g.show(1, false) })
	if m := next(t, msgs); m.T != ui.MsgReplace || m.Screen.ID != "view:p2" || m.Screen.Body[0].Turn != 3 {
		t.Fatalf("the next photo: %+v", m)
	}
	g.app.Post(func() { g.unfollow() })
	if m := next(t, msgs); m.T != ui.MsgReq || m.Cap != ui.CapOrientationStop {
		t.Fatalf("the page gone, the watch goes on: %+v", m)
	}
	g.app.Post(func() {
		g.event(ui.EventOrientation, orientation(ui.OrientBottomUp, ui.OrientBottomUp))
		g.app.Toast("done")
	})
	if m := next(t, msgs); m.T != ui.MsgToast {
		t.Fatalf("an orientation after the page went: %+v", m)
	}
}

// A phone without an accelerometer refuses the watch: the photo stays as
// it is, and nothing is stopped as its page goes.
func TestPhotoWithoutAccelerometer(t *testing.T) {
	g, shell, msgs := started(t)
	g.app.Post(func() {
		g.photos = []ui.MediaItem{{ID: "p1", Title: "Dusk"}}
		g.show(0, true)
	})
	next(t, msgs)
	req := next(t, msgs)
	if req.T != ui.MsgReq || req.Cap != ui.CapOrientationWatch {
		t.Fatalf("the watch: %+v", req)
	}
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, Err: ui.ErrNoAccelerometer})
	got := make(chan bool)
	for deadline := time.Now().Add(2 * time.Second); ; {
		g.app.Post(func() { got <- g.watching })
		if !<-got {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still watching after the refusal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.app.Post(func() {
		g.event(ui.EventOrientation, orientation(ui.OrientRightUp, ui.OrientRightUp))
		g.unfollow()
		g.app.Toast("done")
	})
	if m := next(t, msgs); m.T != ui.MsgToast {
		t.Fatalf("the page gone, the gallery sent %+v", m)
	}
}
