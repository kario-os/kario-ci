package sdk

import (
	"testing"

	"github.com/kario-os/kario/ui"
)

// An event's text (why a keepalive was lost) reaches OnEventText; an app
// with only OnEvent still hears the event.
func TestEventText(t *testing.T) {
	var got []string
	a := &App{}
	a.OnEvent = func(name, value string) { got = append(got, "event "+name+" "+value) }
	a.OnEventText = func(name, value, text string) { got = append(got, "text "+name+" "+value+" "+text) }
	lost := ui.Msg{T: ui.MsgEvent, Event: ui.EventKeepalive, Value: ui.KeepaliveLost, Text: ui.KeepaliveLostFull}
	a.dispatch(lost)
	a.dispatch(ui.Msg{T: ui.MsgEvent, Event: ui.EventKeepalive, Value: ui.KeepaliveData})
	a.OnEventText = nil
	a.dispatch(lost)
	want := []string{
		"text keepalive lost full",
		"event keepalive data",
		"event keepalive lost",
	}
	if len(got) != len(want) {
		t.Fatalf("heard %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("heard %q, want %q", got, want)
			break
		}
	}
}

// The view event reaches OnView as a ViewEvent, in place of OnEvent, the
// focus with it where the page asked for that; an app without OnView hears
// it with OnEvent.
func TestViewEvent(t *testing.T) {
	var views []ViewEvent
	var events []string
	a := &App{}
	a.OnEvent = func(name, value string) { events = append(events, name+" "+value) }
	a.OnView = func(e ViewEvent) { views = append(views, e) }
	view := ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: `{"screen":"chat","first":"m:3","last":"m:9"}`}
	a.dispatch(view)
	if want := (ViewEvent{Screen: "chat", First: "m:3", Last: "m:9"}); len(views) != 1 || views[0] != want || len(events) != 0 {
		t.Fatalf("OnView heard %+v, OnEvent %q; want %+v only", views, events, want)
	}
	focus := ui.Msg{T: ui.MsgEvent, Event: ui.EventView, Value: `{"screen":"theme","first":"","last":"","focus":"theme:1"}`}
	a.dispatch(focus)
	if want := (ViewEvent{Screen: "theme", Focus: "theme:1"}); len(views) != 2 || views[1] != want {
		t.Fatalf("OnView heard %+v; want %+v last", views, want)
	}
	a.OnView = nil
	a.dispatch(view)
	if len(events) != 1 || events[0] != "view "+view.Value {
		t.Fatalf("without OnView, OnEvent heard %q", events)
	}
}
