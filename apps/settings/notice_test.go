package main

import (
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// Settings' notices open their page once its answers are in. Settings left
// on that page refreshes it in place: a second copy pushed on top came in
// after the keys pressed on the first and put the focus back at the top
// (the app's data limit case had to stop Settings before its notice, night
// pass 361). From another page the notice opens the page.
func TestNoticesOnTheirPages(t *testing.T) {
	const browser = "com.phone.browser"
	for _, c := range []struct {
		notif, page string
		build       func(p *app) ui.Screen
	}{
		{ui.NotifUnusedPerms, "perms", (*app).permsScreen},
		{ui.NotifBgLocation, "location", (*app).locationScreen},
		{ui.NotifBgLocationUse + ":" + browser, "location", (*app).locationScreen},
		{ui.NotifSOSLocation, "location", (*app).locationScreen},
		{ui.NotifDataUsage, "traffic", (*app).trafficScreen},
		{ui.NotifDataRoaming, groupPrefix + "mobile", (*app).mobilePage},
		{ui.NotifSystemUpdate, "update", (*app).updateScreen},
		{ui.NotifReports, "reports", (*app).reportsScreen},
		{ui.NotifStorage, "storage", (*app).storageScreen},
		{ui.NotifDataCheck, "storage", (*app).storageScreen},
		{ui.NotifIdentity, "storage", (*app).storageScreen},
		{ui.NotifBatterySaver, "battery", (*app).batteryScreen},
		{ui.NotifPurchaseAsk + ":ask-0123456789abcdef", "minor-asks", (*app).minorAsksScreen},
	} {
		t.Run(c.notif+" on its page", func(t *testing.T) {
			p, pages := noticeRig(t)
			p.a.Post(func() {
				p.push(c.build(p))
				p.openNotif(c.notif)
			})
			pages.want(c.page, ui.MsgPush, "the page Settings was left on")
			pages.want(c.page, ui.MsgUpdate, "the notice")
		})
		t.Run(c.notif+" from another page", func(t *testing.T) {
			p, pages := noticeRig(t)
			p.a.Post(func() { p.openNotif(c.notif) })
			pages.want(c.page, ui.MsgPush, "the notice")
		})
	}

	// The app's data limit opens the app's page over Data usage.
	notif, page := ui.NotifAppDataLimit+":"+browser, "appdata:"+browser
	t.Run("app-data-limit on its page", func(t *testing.T) {
		p, pages := noticeRig(t)
		p.a.Post(func() {
			p.push(p.trafficScreen())
			p.push(p.appDataScreen(browser))
			p.openNotif(notif)
		})
		pages.want("traffic", ui.MsgPush, "Data usage under the app's page")
		pages.want(page, ui.MsgPush, "the page Settings was left on")
		pages.want("traffic", ui.MsgUpdate, "the notice's Data usage")
		pages.want(page, ui.MsgUpdate, "the notice")
	})
	t.Run("app-data-limit on Data usage", func(t *testing.T) {
		p, pages := noticeRig(t)
		p.a.Post(func() {
			p.push(p.trafficScreen())
			p.openNotif(notif)
		})
		pages.want("traffic", ui.MsgPush, "the page Settings was left on")
		pages.want("traffic", ui.MsgUpdate, "the notice's Data usage")
		pages.want(page, ui.MsgPush, "the notice")
	})
	t.Run("app-data-limit from another page", func(t *testing.T) {
		p, pages := noticeRig(t)
		p.a.Post(func() { p.openNotif(notif) })
		pages.want("traffic", ui.MsgPush, "the notice's Data usage")
		pages.want(page, ui.MsgPush, "the notice")
	})
}

// noticePages is what the app sent of its pages, in order.
type noticePages struct {
	t    *testing.T
	msgs <-chan ui.Msg
}

// want takes the next message for page id, which must be of type typ.
func (n noticePages) want(id, typ, what string) {
	n.t.Helper()
	for {
		select {
		case m := <-n.msgs:
			if m.Screen == nil || m.Screen.ID != id {
				continue
			}
			if m.T != typ {
				n.t.Fatalf("%s: %s %s, want %s", what, m.T, id, typ)
			}
			return
		case <-time.After(5 * time.Second):
			n.t.Fatalf("%s: nothing for %s", what, id)
		}
	}
}

// noticeRig starts Settings on its root against a Shell that answers every
// request with nothing.
func noticeRig(t *testing.T) (*app, noticePages) {
	t.Helper()
	others := make(chan ui.Msg, 256)
	p, shell, reqs := fakeShellWith(t, others)
	go func() {
		for m := range reqs {
			_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: []byte("null")})
		}
	}()
	p.a.Post(func() {
		p.started = true
		p.a.Reset(ui.Screen{ID: "root", Title: "Settings"})
	})
	return p, noticePages{t: t, msgs: others}
}
