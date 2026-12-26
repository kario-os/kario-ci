package shell

import (
	"fmt"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// An app's own action from the notification centre: one asking for text
// (a quick reply) opens the reply screen; sending hands the text to the
// app in the background and clears the notification.
func TestQuickReply(t *testing.T) {
	app := &App{M: &Manifest{ID: "com.example.chat", Name: "C", Permissions: []string{ui.PermNotify}}}
	// The reply starts the app, its log in RunDir and its data in StateDir.
	c := &Core{cfg: Config{RunDir: t.TempDir(), StateDir: t.TempDir()}, log: log.New(io.Discard, "", 0),
		sys: &App{system: true, M: &Manifest{ID: "system"}}}
	c.sys.stack = []*View{newView(ui.Screen{ID: "sys.home"})}
	c.notify(app, ui.Notification{ID: "thread:z", Title: "Z", Body: "hi",
		Actions: []ui.Action{{ID: "reply", Label: "Reply", Key: "r", Input: "Reply to Z"}}})
	c.openSystem("sys.notifs")
	c.Key(Key{Name: KeyRunes, Runes: []rune("r")})
	top := c.sys.top()
	if top.S.ID != "sys.reply" {
		t.Fatalf("after r the screen is %s", top.S.ID)
	}
	top.inputs["text"] = "OK"
	c.systemAction(top, nil, ui.Action{ID: "reply_ok"})
	if id := c.sys.top().S.ID; id != "sys.notifs" {
		t.Fatalf("after sending the screen is %s", id)
	}
	if len(c.notifs) != 0 {
		t.Fatalf("the notification stayed: %d", len(c.notifs))
	}
	if len(app.pushQ) != 1 || app.pushQ[0].T != ui.MsgNotifAction || app.pushQ[0].Action != "reply" ||
		app.pushQ[0].Value != "thread:z" || app.pushQ[0].Text != "OK" {
		t.Fatalf("the app gets %+v", app.pushQ)
	}
}

// A notification's banner goes with the notification. Opened from the
// centre, the page it opens shows what the banner told of, and the banner
// stood over that page's title for the rest of its 4 s (night pass 349: a
// multimedia message's thread, then in the pixel renderer the standby
// screen behind the next case's dialog). Cleared, it goes too; the banner
// of a notification still in the centre stays.
func TestBannerGoesWithItsNotification(t *testing.T) {
	lt, apps := stCore(t)
	c, msgs, calc, snake := lt.c, apps[appMessages], apps["com.phone.calc"], apps["com.phone.snake"]
	c.cfg.W, c.cfg.H = 40, 20
	dev := Device{Width: 480, Height: 640, Scale: 2}
	// banner is the frame's, which the text renderer draws over the title
	// row.
	banner := func() string {
		t.Helper()
		f := c.Frame(dev)
		title := strings.TrimSpace(strings.Split(c.Render().Plain(), "\n")[1])
		if f.Banner == nil && strings.Contains(title, " · ") || f.Banner != nil && title != f.Banner[0] {
			t.Fatalf("the frame's banner %q, the text renderer's title row %q", f.Banner, title)
		}
		return strings.Join(f.Banner, " / ")
	}
	row := func(n *notif) string {
		for i, x := range c.notifs {
			if x == n {
				return fmt.Sprintf("n:%d", i)
			}
		}
		t.Fatalf("%s's notification is not in the centre", n.app.M.ID)
		return ""
	}

	c.addNotif(msgs, ui.Notification{ID: "sms:t1", Title: "13800000007", Body: "Hiking at the weekend?"})
	if got := banner(); got != "messages · 13800000007 / Hiking at the weekend?" {
		t.Fatalf("the new message's banner: %q", got)
	}
	c.openSystem("sys.notifs")
	c.sys.top().focus = row(c.notifs[0])
	c.Key(Named(KeyEnter))
	if c.fg != msgs {
		t.Fatalf("opened: foreground %v", c.fg)
	}
	if got := banner(); got != "" {
		t.Errorf("opened, its banner stays over the thread: %q", got)
	}

	c.GoHome()
	c.addNotif(calc, ui.Notification{ID: "done", Title: "Done", Body: "42"})
	c.addNotif(snake, ui.Notification{ID: "score", Title: "Score", Body: "7"})
	older, newer := c.notifs[1], c.notifs[0]
	if older.app != calc || newer.app != snake || banner() != "snake · Score / 7" {
		t.Fatalf("two notifications: %s then %s, banner %q", older.app.M.ID, newer.app.M.ID, banner())
	}
	c.clearNotifs(calc)
	if got := banner(); got != "snake · Score / 7" {
		t.Errorf("another app's notification taken back, the banner of one in the centre is %q", got)
	}
	c.openSystem("sys.notifs")
	c.sys.top().focus = row(newer)
	c.Key(Runes("d"))
	if got := banner(); got != "" || len(c.notifs) != 0 {
		t.Errorf("cleared, its banner stays: %q (%d in the centre)", got, len(c.notifs))
	}
}

// Regression: a notification's banner stood over the notification centre's
// title and first row, which is that notification, for the rest of its 4 s:
// the user who opens the centre as a text comes in reads nothing there (the
// 2.8-inch screen's journeys). In the centre a notification's banner goes,
// a new one's is not shown, and the battery's notice still is.
func TestNoBannerOverTheNotificationCentre(t *testing.T) {
	lt, apps := stCore(t)
	c, msgs := lt.c, apps[appMessages]
	c.addNotif(msgs, ui.Notification{ID: "sms:t1", Title: "13800000002", Body: "Home at seven"})
	if c.bannerUp() == nil {
		t.Fatal("no banner for the new message")
	}
	c.openSystem("sys.notifs")
	if b := c.bannerUp(); b != nil {
		t.Errorf("the centre open, the banner %q stands over its first row", b.title)
	}
	c.addNotif(msgs, ui.Notification{ID: "sms:t2", Title: "13800000003", Body: "Where are you?"})
	if b := c.bannerUp(); b != nil {
		t.Errorf("a message in while the centre is open, its banner %q stands over the centre", b.title)
	}
	if got := c.sys.top().S.Body; len(got) == 0 || !strings.Contains(fmt.Sprint(got), "Where are you?") {
		t.Errorf("the centre does not list the new message: %v", got)
	}
	c.banner = &banner{title: "Battery empty", body: "Powering off", until: time.Now().Add(time.Minute)}
	if c.bannerUp() == nil {
		t.Error("the centre hides the battery's notice")
	}
}

func TestNotificationLimits(t *testing.T) {
	spam := &App{M: &Manifest{ID: "com.example.spam", Name: "S", Permissions: []string{ui.PermNotify}}}
	other := &App{M: &Manifest{ID: "com.example.other", Name: "O", Permissions: []string{ui.PermNotify}}}
	c := &Core{log: log.New(io.Discard, "", 0)}
	c.notify(other, ui.Notification{ID: "keep", Title: "keep"})
	for i := 0; i < 40; i++ {
		c.notify(spam, ui.Notification{ID: fmt.Sprint(i), Title: "spam"})
	}
	if len(spam.alerts) != notifyAlertsPerMinute {
		t.Fatalf("%d alerts in a minute, want %d", len(spam.alerts), notifyAlertsPerMinute)
	}
	n := 0
	for _, x := range c.notifs {
		if x.app == spam {
			n++
		}
	}
	if n != maxNotifsPerApp || c.notifs[len(c.notifs)-1].app != other {
		t.Fatalf("%d kept for the spammer; the other app's notification must stay", n)
	}
	if c.notifs[0].n.ID != "39" {
		t.Fatalf("newest first, got %s", c.notifs[0].n.ID)
	}
}

// An app's notification title shows on one line (the centre, a banner,
// the lock screen, the outer display): each run of line breaks and tabs a
// space, CR and the other control characters left out; its body keeps its
// lines. Before, the title was kept as the app sent it.
func TestNotificationTitleIsOneLine(t *testing.T) {
	app := &App{M: &Manifest{ID: "com.example.shop", Name: "S", Permissions: []string{ui.PermNotify}}}
	c := &Core{log: log.New(io.Discard, "", 0)}
	c.notify(app, ui.Notification{ID: "1", Title: "Paid\t$66\r\nat\u2028noon\x1b", Body: "Order 1\nOrder 2"})
	if len(c.notifs) != 1 {
		t.Fatalf("%d notifications kept", len(c.notifs))
	}
	if n := c.notifs[0].n; n.Title != "Paid $66 at noon" || n.Body != "Order 1\nOrder 2" {
		t.Fatalf("kept title %q, body %q", n.Title, n.Body)
	}
}

// Alerts on a clock set back since (by the user, the network, the next
// part of a selftest) are long ago: the app's next notifications alert,
// up to the minute's budget again, instead of staying silent until the
// clock is back there.
func TestAlertsAfterTheClockWentBack(t *testing.T) {
	app := &App{M: &Manifest{ID: "com.phone.settings", Name: "S", Permissions: []string{ui.PermNotify}}}
	c := &Core{log: log.New(io.Discard, "", 0)}
	c.clockSkew = 12 * time.Hour
	for i := range notifyAlertsPerMinute {
		c.notify(app, ui.Notification{ID: fmt.Sprint("ahead", i), Title: "ahead"})
	}
	c.clockSkew = 0
	for i := range notifyAlertsPerMinute + 1 {
		c.banner = nil
		c.notify(app, ui.Notification{ID: fmt.Sprint("now", i), Title: "now"})
		if alerted := c.banner != nil; alerted != (i < notifyAlertsPerMinute) {
			t.Fatalf("notification %d after the clock went back 12 hours: alerted %v", i+1, alerted)
		}
	}
}
