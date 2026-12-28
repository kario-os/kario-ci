package shell

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/led"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/ui"
)

// A conversation read on another device: the app takes back what the
// phone shows of it (notify.cancel@2), frozen as it is when that change
// comes in the background, and its calls are answered as its other
// notify.* calls are, without waking it. Its own notification of the
// thread and the one its push showed leave the centre and the light goes
// out with them; its other conversation's, its reminder waiting and
// another app's notification of a thread of the same name stay. One by
// its ID leaves the open centre; all takes its reminder, never the other
// app's. Before, notify.cancel reached only scheduled notifications: the
// notification of a chat read elsewhere stayed until the user cleared it.
// The lines are the apps' own, as they write them.
func TestWithdrawThread(t *testing.T) {
	chat := &App{M: &Manifest{ID: "com.example.chat", Name: "Chat", Permissions: []string{ui.PermNotify}},
		running: true, ready: true, frozen: true, out: make(chan outbound, 16)}
	other := &App{M: &Manifest{ID: "com.example.other", Name: "Other", Permissions: []string{ui.PermNotify}}}
	none := &App{M: &Manifest{ID: "com.example.none", Name: "None"}, running: true, out: make(chan outbound, 4)}
	c := schedCore(t, filepath.Join(t.TempDir(), "scheduled.json"), chat, other, none)
	c.screen.light, c.screen.off = led.NewSim("test"), true
	send := func(a *App, line string) {
		t.Helper()
		var m ui.Msg
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		c.appMsg(a, m)
	}
	cancel := func(a *App, req int, args string) string {
		t.Helper()
		send(a, fmt.Sprintf(`{"t":"req","req":%d,"cap":"notify.cancel@2","args":%s}`, req, args))
		select {
		case o := <-a.out:
			if o.m.T != ui.MsgRes || o.m.Req != req {
				t.Fatalf("%s: the app got %+v", args, o.m)
			}
			if !o.m.OK {
				return "error: " + o.m.Err
			}
			return string(o.m.Data)
		default:
			t.Fatalf("%s: no answer", args)
			return ""
		}
	}
	shown := func() string {
		var ids []string
		for _, x := range c.notifs {
			ids = append(ids, x.app.M.Name+" "+x.n.ID)
		}
		return strings.Join(ids, ", ")
	}
	centre := func() string { return fmt.Sprint(c.sys.top().S.Body) }

	send(chat, `{"t":"notify","notif":{"id":"msg:w","title":"Wang Wu","body":"See you at seven","thread":"w"}}`)
	send(chat, `{"t":"notify","notif":{"id":"msg:z","title":"Zhang San","body":"Hello","thread":"z"}}`)
	c.pushMsg(push.Message{ID: "p1", App: chat.M.ID, Title: "Zhang San", Body: "Are you there?", Thread: "z"})
	send(other, `{"t":"notify","notif":{"id":"z","title":"Other","body":"Its own z","thread":"z"}}`)
	if _, err := c.sched.schedule(chat.M.ID, ui.ScheduledNotif{ID: "remind", At: at(time.Now().Add(time.Hour)), Title: "Call Zhang San"}, c.now()); err != nil {
		t.Fatal(err)
	}
	for _, x := range c.notifs {
		x.seen = x.app != chat || x.n.ID == "msg:w"
	}
	c.updateLight()
	if got := shown(); got != "Other z, Chat thread:z, Chat msg:z, Chat msg:w" || c.Light() == "off" {
		t.Fatalf("before: %s; the light %s", got, c.Light())
	}

	if got := cancel(chat, 1, `{"thread":"z"}`); got != `{"cancelled":0,"withdrawn":2}` {
		t.Fatalf("the thread taken back: %s", got)
	}
	if got := shown(); got != "Other z, Chat msg:w" {
		t.Errorf("left in the centre: %s", got)
	}
	if c.Light() != "off" {
		t.Errorf("nothing unseen left, the light shows %s", c.Light())
	}
	if len(c.ScheduledFor(chat.M.ID)) != 1 {
		t.Error("taking back a thread cancelled the reminder")
	}

	c.openSystem("sys.notifs")
	if !strings.Contains(centre(), "See you at seven") {
		t.Fatalf("the centre does not list the other conversation: %s", centre())
	}
	if got := cancel(chat, 2, `{"id":"msg:w"}`); got != `{"cancelled":0,"withdrawn":1}` {
		t.Fatalf("one taken back by its ID: %s", got)
	}
	if strings.Contains(centre(), "See you at seven") || !strings.Contains(centre(), "Its own z") {
		t.Errorf("the open centre after it: %s", centre())
	}

	if got := cancel(chat, 3, `{"all":true}`); got != `{"cancelled":1,"withdrawn":0}` || shown() != "Other z" || len(c.ScheduledFor(chat.M.ID)) != 0 {
		t.Errorf("all taken back: %s; left %s and %d waiting", got, shown(), len(c.ScheduledFor(chat.M.ID)))
	}
	if !chat.frozen {
		t.Error("the app was woken for its calls")
	}
	if got := cancel(chat, 4, `{}`); !strings.HasPrefix(got, "error: notify.cancel@2 takes") {
		t.Errorf("nothing named: %s", got)
	}
	if got := cancel(none, 1, `{"all":true}`); !strings.Contains(got, "permission") || shown() != "Other z" {
		t.Errorf("without the notifications permission: %s; left %s", got, shown())
	}
}
