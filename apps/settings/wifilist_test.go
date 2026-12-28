package main

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// Each network on the Wi-Fi page has its signal as the row's icon, the
// status bar's fan with a lock for a secured network (report 017 §9.5),
// not a block of trailing text.
func TestWifiRowsHaveTheFan(t *testing.T) {
	p := &app{wifi: ui.WifiState{Backend: "iwd", Enabled: true, Networks: []ui.WifiNet{
		{SSID: "Home", Security: "psk", Signal: 3, Connected: true},
		{SSID: "Cafe", Security: "open", Signal: 1},
		{SSID: "Office", Security: "8021x", Signal: 0},
	}}}
	want := map[string]ui.WifiIcon{"net:Home": {Bars: 3, Secured: true}, "net:Cafe": {Bars: 1}, "net:Office": {Bars: 0, Secured: true}}
	for _, n := range p.wifiScreen().Body {
		w, ok := want[n.ID]
		if !ok {
			continue
		}
		delete(want, n.ID)
		if n.Wifi == nil || *n.Wifi != w || n.Trailing != "" {
			t.Errorf("%s: wifi %+v, trailing %q; want %+v and no trailing text", n.ID, n.Wifi, n.Trailing, w)
		}
	}
	if len(want) > 0 {
		t.Fatalf("rows missing: %v", want)
	}
}

// linkShell is Settings with a fake Shell that holds its pages as the
// Shell does (a reset leaves one, a push adds one; nothing is popped).
type linkShell struct {
	t     *testing.T
	p     *app
	shell *wire.Conn
	reqs  <-chan ui.Msg
	msgs  chan ui.Msg
	pages []string
	last  ui.Screen // the page that went up last
}

func newLinkShell(t *testing.T) *linkShell {
	msgs := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, msgs)
	return &linkShell{t: t, p: p, shell: shell, reqs: reqs, msgs: msgs}
}

func (l *linkShell) do(fn func()) {
	done := make(chan bool)
	l.p.a.Post(func() { fn(); done <- true })
	<-done
}

// until follows the pages until one with that ID goes up.
func (l *linkShell) until(id, why string) {
	l.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-l.msgs:
			if m.Screen == nil {
				continue
			}
			switch m.T {
			case ui.MsgReset:
				l.pages = []string{m.Screen.ID}
			case ui.MsgPush:
				l.pages = append(l.pages, m.Screen.ID)
			default:
				continue
			}
			l.last = *m.Screen
			if m.Screen.ID == id {
				return
			}
		case <-end:
			l.t.Fatalf("%s: no page %s (pages %v)", why, id, l.pages)
		}
	}
}

// still: nothing new goes up for a while.
func (l *linkShell) still(why string) {
	l.t.Helper()
	end := time.After(200 * time.Millisecond)
	for {
		select {
		case m := <-l.msgs:
			if (m.T == ui.MsgReset || m.T == ui.MsgPush) && m.Screen != nil {
				l.t.Fatalf("%s: %s went up", why, m.Screen.ID)
			}
		case <-end:
			return
		}
	}
}

func (l *linkShell) req(cap string) ui.Msg {
	l.t.Helper()
	end := time.After(2 * time.Second)
	for {
		select {
		case m := <-l.reqs:
			if m.Cap == cap {
				return m
			}
		case <-end:
			l.t.Fatalf("no %s", cap)
		}
	}
}

// The setup wizard's network (ui.LinkSettingsPage + "wifi:<ssid>") opens
// the Wi-Fi page alone, joining it as its row's Connect does: one that
// needs a password asks for it on a page above.
func TestWifiLinkJoins(t *testing.T) {
	l := newLinkShell(t)
	go l.do(func() { l.p.show(ui.LinkSettingsPage + "wifi:Cafe 2G") })
	join := l.req(ui.CapWifiConnect)
	var args ui.WifiArgs
	if err := json.Unmarshal(join.Args, &args); err != nil || args.SSID != "Cafe 2G" || args.Passphrase != "" {
		t.Fatalf("joined %s (%v)", join.Args, err)
	}
	if err := l.shell.Send(ui.Msg{T: ui.MsgRes, Req: join.Req, Err: "iwd: " + ui.ErrNeedPassphrase}); err != nil {
		t.Fatal(err)
	}
	l.until("wifipass:Cafe 2G", "the password")
	if !slices.Equal(l.pages, []string{"wifi", "wifipass:Cafe 2G"}) {
		t.Fatalf("pages %v, want the password page above the Wi-Fi page alone", l.pages)
	}
}

// The setup wizard's Wi-Fi (ui.LinkSettingsPage + "wifi") is the Wi-Fi
// page as Settings' only page, so that its Back goes back to the wizard;
// leaving Settings puts the root back and ends the page's refreshes. The
// palette's "wifi" still focuses the row on the root.
func TestWifiPageAlone(t *testing.T) {
	l := newLinkShell(t)
	go func() {
		for range l.reqs {
		}
	}()
	radio := func() (r string) {
		l.do(func() { r = l.p.radioPage })
		return r
	}
	l.do(func() { l.p.show(ui.LinkSettingsPage + "wifi") })
	l.until("wifi", "the wizard's link")
	if !slices.Equal(l.pages, []string{"wifi"}) || radio() != "wifi" {
		t.Fatalf("the wizard's link: pages %v, refreshing %q", l.pages, radio())
	}
	l.do(func() { l.p.lifecycle(ui.StateBackground) })
	l.until("root", "leaving")
	if !slices.Equal(l.pages, []string{"root"}) || radio() != "" {
		t.Fatalf("left: pages %v, refreshing %q", l.pages, radio())
	}

	l.do(func() { l.p.show("wifi") })
	l.until("root", "the palette's link")
	if !slices.Equal(l.pages, []string{"root"}) || l.last.Focus != "wifi" {
		t.Fatalf("the palette's link: pages %v, focus %q", l.pages, l.last.Focus)
	}
	l.do(func() { l.p.lifecycle(ui.StateBackground) })
	l.still("leaving the root")
}
