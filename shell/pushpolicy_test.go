package shell

import (
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The Shell drops a push the gateway delivers again, and keeps its id only
// while the gateway could still deliver it (until it expires there): days
// of pushes leave the ids of the messages still alive, not one for every
// push since the Shell started; messages that live for a month are capped.
func TestPushSeenForgetsExpiredMessages(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	msg := func(id string, ttl time.Duration) push.Message {
		return push.Message{ID: id, App: "org.example.gone", Expires: c.now().Add(ttl).UnixMilli()}
	}
	again := msg("again", 2*time.Hour)
	c.pushMsg(again)
	for i := range 3000 {
		c.clockSkew += time.Minute
		c.pushMsg(msg(strconv.Itoa(i), time.Hour))
		if i == 60 {
			before := c.lastPushAt
			c.clockSkew += time.Second
			c.pushMsg(again)
			if !c.lastPushAt.Equal(before) {
				t.Fatal("a push delivered again within its lifetime was taken again")
			}
		}
	}
	if n := len(c.pushSeen); n > 300 {
		t.Fatalf("%d push ids kept after 3000 pushes a minute apart that each live an hour", n)
	}
	for i := range 12000 {
		c.clockSkew += time.Millisecond
		c.pushMsg(msg("month"+strconv.Itoa(i), 30*24*time.Hour))
	}
	if n := len(c.pushSeen); n > 4096 {
		t.Fatalf("%d push ids kept after 12000 pushes that live a month", n)
	}
	before := c.lastPushAt
	c.clockSkew += time.Second
	c.pushMsg(msg("month11999", time.Hour))
	if !c.lastPushAt.Equal(before) {
		t.Fatal("the newest push was forgotten")
	}
	for i := range 6000 {
		c.pushMsg(msg("burst"+strconv.Itoa(i), 30*24*time.Hour))
	}
	if n := len(c.pushSeen); n > 4096 {
		t.Fatalf("%d push ids kept after 6000 pushes that expire in the same millisecond", n)
	}
}

func TestVoIPStrikes(t *testing.T) {
	a := &App{M: &Manifest{ID: "com.example.voip"}}
	c := &Core{log: log.New(io.Discard, "", 0), apps: []*App{a}}
	for i := 0; i < voipStrikes; i++ {
		if c.voipDemoted(a) {
			t.Fatalf("demoted after %d strikes", i)
		}
		a.voipDue = c.now().Add(-time.Second)
		c.checkVoIP()
	}
	if !c.voipDemoted(a) {
		t.Fatal("not demoted after repeated misses")
	}
	a.voipDue = c.now().Add(time.Minute)
	c.checkVoIP()
	if len(a.voipStrikes) != voipStrikes {
		t.Fatal("a strike before the deadline")
	}
	c.clockSkew = voipStrikeWindow + time.Hour
	if c.voipDemoted(a) {
		t.Fatal("old strikes still count")
	}
}

func TestDropCollapsed(t *testing.T) {
	ev := func(id, key string) ui.Msg {
		raw, _ := json.Marshal(ui.PushEvent{ID: id, Data: "d", Collapse: key})
		return ui.Msg{T: ui.MsgEvent, Event: "push", Value: string(raw)}
	}
	a := &App{M: &Manifest{ID: "com.example.a"}, pushQ: []ui.Msg{ev("1", "unread"), ev("2", ""), ev("3", "score")}}
	c := &Core{log: log.New(io.Discard, "", 0)}
	c.dropCollapsed(a, "unread")
	if len(a.pushQ) != 2 {
		t.Fatalf("%d left, want 2", len(a.pushQ))
	}
	for _, m := range a.pushQ {
		var pe ui.PushEvent
		_ = json.Unmarshal([]byte(m.Value), &pe)
		if pe.Collapse == "unread" {
			t.Fatal("collapsed push kept")
		}
	}
}

// phone-pushd was down at the uninstall, so the Shell still owes it the
// app's unregister, and the app is installed again under the id: until
// pushd took it the Shell gives the new install no token, so a push for the
// id is the old install's. It does not reach the app. Before, the Shell
// handed the new install every push pushd sent before the unregister.
func TestPushForAnUninstallPushdHasNotTaken(t *testing.T) {
	k := newKeepTest(t)
	c, a := k.c, k.a
	c.broker.forgets = loadForgets(filepath.Join(t.TempDir(), "svc-forget.json"), t.Logf)
	c.broker.forgets.add(a.M.ID, svc.Pushd)
	c.pushMsg(push.Message{ID: "m1", App: a.M.ID, Data: "for the old install"})
	if len(a.out) != 0 {
		t.Fatalf("the reinstalled app got the old install's push: %+v", <-a.out)
	}
	c.broker.forgets.done(svc.Pushd, a.M.ID)
	c.pushMsg(push.Message{ID: "m2", App: a.M.ID, Data: "for the new install"})
	if len(a.out) != 1 {
		t.Fatal("the push after pushd took the unregister never reached the app")
	}
}

// The Shell's log names each push, the app it went to and how long after
// the gateway took it: a reply that came late or not at all shows how far
// it got (a failed emulator selftest keeps the log, docs/40 §2).
func TestPushLoggedWithItsAge(t *testing.T) {
	k := newKeepTest(t)
	c, a := k.c, k.a
	var logged syncBuffer
	c.log = log.New(&logged, "", 0)
	c.pushMsg(push.Message{ID: "m1", App: a.M.ID, Data: "d", Sent: time.Now().Add(-1500 * time.Millisecond).UnixMilli()})
	c.pushMsg(push.Message{ID: "m2", App: a.M.ID, Data: "d"})
	if len(a.out) != 2 {
		t.Fatalf("%d pushes reached the app, want 2", len(a.out))
	}
	got := logged.String()
	if !regexp.MustCompile(`push m1 for org\.example\.chat: taken by the gateway (1\.[5-9][0-9]*|[2-9](\.[0-9]+)?)s before`).MatchString(got) {
		t.Errorf("the log says\n%s\nwant the push, its app and its age", got)
	}
	if !strings.Contains(got, "push m2 for org.example.chat: sent at an unknown time") {
		t.Errorf("the log says\n%s\nwant a push without a time said so", got)
	}
}

// After the keystore was cleared every running app hears that its push key
// changed, even one over its wake budget; stopped apps are not started.
func TestPushKeyChanged(t *testing.T) {
	busy := &App{M: &Manifest{ID: "com.example.busy"}, running: true}
	for i := 0; i < pushWakesPerHour; i++ {
		busy.pushWakes = append(busy.pushWakes, time.Now())
	}
	stopped := &App{M: &Manifest{ID: "com.example.stopped"}}
	c := &Core{log: log.New(io.Discard, "", 0), apps: []*App{busy, stopped}}
	c.pushKeyChanged()
	if len(busy.pushQ) != 1 || busy.pushQ[0].Event != ui.EventPushKeyChanged {
		t.Fatalf("the running app gets %+v", busy.pushQ)
	}
	if stopped.running || len(stopped.pushQ) != 0 {
		t.Fatal("a stopped app was started for the new key")
	}
}
