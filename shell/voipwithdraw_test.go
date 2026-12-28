package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// callsCore is a Shell, its loop not turning, with the VoIP apps
// com.test.a (A) and com.test.b (B), and the log it writes.
func callsCore(t *testing.T) (*Core, *syncBuffer) {
	t.Helper()
	apps := t.TempDir()
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(apps, id)
		_ = os.MkdirAll(dir, 0o755)
		m := `{"id": "com.test.` + id + `", "name": "` + strings.ToUpper(id) + `", "exec": "true", "permissions": ["voip"]}`
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run, err := os.MkdirTemp("", "voipwithdraw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	log := &syncBuffer{}
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: run, StateDir: t.TempDir(), Log: io.MultiWriter(log, testLog(t))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	c.booted = time.Now().Add(-bootDuration)
	return c, log
}

// An app whose caller hung up before the call was answered withdraws it
// (withdraw_call): that call's screen goes at once, its ring once none of
// the app's calls rings, and the system leaves the notice of a missed call
// a call rung out leaves. The app, which said so, is not told: no
// notif_action comes before the ping that follows.
func TestCallWithdrawnByItsApp(t *testing.T) {
	if !alone(t) {
		return
	}
	c, a, rd, app := anrRig(t)
	_ = c.onLoop(func() error { a.M.Permissions = append(a.M.Permissions, ui.PermVoIP); return nil })
	send := func(m ui.Msg) {
		t.Helper()
		b, _ := json.Marshal(m)
		if _, err := app.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	ring := "voip-ring:" + a.M.ID
	send(ui.Msg{T: ui.MsgNotify, Notif: &ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"}})
	send(ui.Msg{T: ui.MsgNotify, Notif: &ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"}})
	until(t, c, "incoming-call screen for both calls", func() bool {
		return ringScreen(c, a, "ring:1") != nil && ringScreen(c, a, "ring:2") != nil && c.sysWant[ring]
	})

	send(ui.Msg{T: ui.MsgWithdrawCall, Value: "ring:1"})
	until(t, c, "end of the withdrawn call's screen", func() bool { return ringScreen(c, a, "ring:1") == nil })
	_ = c.onLoop(func() error {
		if ringScreen(c, a, "ring:2") == nil || !c.sysWant[ring] {
			t.Errorf("withdrawing ring:1 took ring:2's screen (up %v) or the ring (sounds %v)", ringScreen(c, a, "ring:2") != nil, c.sysWant[ring])
		}
		if missedNotice(c, a, "Zhang San") == nil || missedNotice(c, a, "Li Si") != nil {
			t.Errorf("after ring:1 was withdrawn, notifications: %q", notifTitles(c))
		}
		return nil
	})

	send(ui.Msg{T: ui.MsgWithdrawCall, Value: "ring:2"})
	until(t, c, "end of the second call's screen", func() bool { return ringScreen(c, a, "ring:2") == nil })
	var seq string
	_ = c.onLoop(func() error {
		if c.sysWant[ring] {
			t.Error("its last call withdrawn, the ring sounds on")
		}
		if missedNotice(c, a, "Li Si") == nil {
			t.Errorf("no missed-call notice for ring:2; notifications: %q", notifTitles(c))
		}
		a.ping.sent = time.Time{}
		c.probe(a)
		seq = strconv.Itoa(a.ping.seq)
		return nil
	})
	_ = app.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no ping %s: %v", seq, err)
		}
		var m ui.Msg
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if m.T == ui.MsgNotifAction {
			t.Fatalf("the app was told of a call it withdrew: %s", line)
		}
		if m.T == ui.MsgPing && m.Value == seq {
			break
		}
	}
}

// An app withdraws its own calls only: another app's call of the same ID
// rings on, and the withdrawal is ignored as one of an ID with none of its
// calls ringing. Its own call of that ID is the one it takes down.
func TestCallWithdrawnOnlyByItsApp(t *testing.T) {
	c, log := callsCore(t)
	a, b := c.appByID("com.test.a"), c.appByID("com.test.b")
	c.notify(a, ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"})
	c.appMsg(b, ui.Msg{T: ui.MsgWithdrawCall, Value: "ring:1"})
	if ringScreen(c, a, "ring:1") == nil || !c.sysWant["voip-ring:com.test.a"] {
		t.Fatalf("B withdrew A's call: A's screen up %v, its ring %v", ringScreen(c, a, "ring:1") != nil, c.sysWant["voip-ring:com.test.a"])
	}
	if n := missedNotice(c, a, "Zhang San"); n != nil {
		t.Fatalf("B's withdrawal left a notice of A's call: %q", n.n.Title)
	}
	if !strings.Contains(log.String(), `com.test.b: withdraw_call "ring:1" ignored`) {
		t.Errorf("B's withdrawal of A's call not logged as ignored:\n%s", log.String())
	}

	c.notify(b, ui.Notification{ID: "ring:1", Kind: "call", Title: "Li Si"})
	c.appMsg(b, ui.Msg{T: ui.MsgWithdrawCall, Value: "ring:1"})
	if ringScreen(c, b, "ring:1") != nil || c.sysWant["voip-ring:com.test.b"] || missedNotice(c, b, "Li Si") == nil {
		t.Errorf("B's own ring:1: screen up %v, ring %v, notifications %q", ringScreen(c, b, "ring:1") != nil, c.sysWant["voip-ring:com.test.b"], notifTitles(c))
	}
	if ringScreen(c, a, "ring:1") == nil || !c.sysWant["voip-ring:com.test.a"] || missedNotice(c, a, "Zhang San") != nil {
		t.Errorf("B withdrawing its ring:1 ended A's: screen up %v, ring %v, notifications %q", ringScreen(c, a, "ring:1") != nil, c.sysWant["voip-ring:com.test.a"], notifTitles(c))
	}
}

// A withdrawal of an ID with no call of the app's ringing (an ID never
// rung, or a call the user declined before the hang-up reached the app) is
// ignored: nothing is taken down and no notice left. It is logged once per
// ID, and for at most maxWithdrawLogged IDs in the app's run.
func TestCallWithdrawnUnknownID(t *testing.T) {
	c, log := callsCore(t)
	a := c.appByID("com.test.a")
	c.notify(a, ui.Notification{ID: "ring:2", Kind: "call", Title: "Li Si"})
	ringScreen(c, a, "ring:2").key(c, Named(KeyEsc))
	if ringScreen(c, a, "ring:2") != nil {
		t.Fatal("declined, ring:2 is still on the screen")
	}
	c.notify(a, ui.Notification{ID: "ring:1", Kind: "call", Title: "Zhang San"})
	withdraw := func(id string) { c.appMsg(a, ui.Msg{T: ui.MsgWithdrawCall, Value: id}) }
	withdraw("ring:9")
	withdraw("ring:9")
	withdraw("ring:2")
	if ringScreen(c, a, "ring:1") == nil || !c.sysWant["voip-ring:com.test.a"] {
		t.Fatalf("an unknown ID took down ring:1 (screen up %v) or the ring (%v)", ringScreen(c, a, "ring:1") != nil, c.sysWant["voip-ring:com.test.a"])
	}
	if missedNotice(c, a, "Li Si") != nil || missedNotice(c, a, "Zhang San") != nil {
		t.Fatalf("an ignored withdrawal left a notice: %q", notifTitles(c))
	}
	for _, id := range []string{"ring:9", "ring:2"} {
		if n := strings.Count(log.String(), fmt.Sprintf(`com.test.a: withdraw_call %q ignored`, id)); n != 1 {
			t.Errorf("withdrawal of %s logged %d times, want once:\n%s", id, n, log.String())
		}
	}
	for i := range 2 * maxWithdrawLogged {
		withdraw(fmt.Sprintf("other:%d", i))
	}
	if n := strings.Count(log.String(), "ignored: no call of its with that ID rings"); n != maxWithdrawLogged {
		t.Errorf("%d ignored withdrawals logged, want %d", n, maxWithdrawLogged)
	}
}

// The system's notice of an app's missed call counts as the app's: an app
// that rings and withdraws more calls than the centre keeps of one app
// pushes out its own oldest notices, never the system's own ("File
// transfer on" here), and spends its own alerts, not the system's. The
// notices go with the app (uninstalled, hidden in minor mode).
func TestMissedCallsCountAsTheirApps(t *testing.T) {
	c, _ := callsCore(t)
	a := c.appByID("com.test.a")
	c.addNotif(c.sys, ui.Notification{ID: "usb-sharing", Title: "File transfer on"})
	sharing := func() bool {
		return slices.ContainsFunc(c.notifs, func(n *notif) bool { return n.app == c.sys && n.n.ID == "usb-sharing" })
	}
	call := func(i int) {
		t.Helper()
		id := fmt.Sprintf("ring:%d", i)
		c.notify(a, ui.Notification{ID: id, Kind: "call", Title: fmt.Sprintf("Caller %d", i)})
		if ringScreen(c, a, id) == nil {
			t.Fatalf("call %s did not ring", id)
		}
		c.withdrawCall(a, id)
	}
	// A minute apart, every one rings.
	for i := range maxNotifsPerApp + 1 {
		c.clockSkew += time.Minute
		call(i)
	}
	if !sharing() {
		t.Fatalf("A's %d missed calls pushed out the system's own notice; notifications: %q", maxNotifsPerApp+1, notifTitles(c))
	}
	if missedNotice(c, a, "Caller 0") != nil || missedNotice(c, a, fmt.Sprintf("Caller %d", maxNotifsPerApp)) == nil {
		t.Errorf("want A's newest %d missed calls; notifications: %q", maxNotifsPerApp, notifTitles(c))
	}

	for i := range notifyAlertsPerMinute {
		call(maxNotifsPerApp + 1 + i)
	}
	c.addNotif(c.sys, ui.Notification{ID: "usb", Title: "Connected to a computer"})
	if b := c.bannerUp(); b == nil || b.of == nil || b.of.n.ID != "usb" {
		t.Errorf("after A's missed calls alerted %d times in a minute, the system's notice got no banner", notifyAlertsPerMinute)
	}

	c.clearNotifs(a)
	if missedNotice(c, a, fmt.Sprintf("Caller %d", maxNotifsPerApp)) != nil || !sharing() {
		t.Errorf("A's notifications cleared: notifications %q", notifTitles(c))
	}
}

// An app's calls ring voipRingsPerMinute times a minute. The next one is
// missed at once: no incoming-call screen and no ring, the system's notice
// of a missed call as for one that rang, and the app is told "missed".
// Another app's call rings all the same, and a minute on so do the app's.
func TestCallOverTheRingLimitIsMissed(t *testing.T) {
	c, log := callsCore(t)
	a, b := c.appByID("com.test.a"), c.appByID("com.test.b")
	a.running, a.ready, a.out = true, true, make(chan outbound, 64)
	ring := "voip-ring:" + a.M.ID
	for i := range voipRingsPerMinute {
		id := fmt.Sprintf("ring:%d", i)
		c.notify(a, ui.Notification{ID: id, Kind: "call", Title: "Zhang San"})
		if ringScreen(c, a, id) == nil {
			t.Fatalf("call %d of the minute did not ring", i+1)
		}
		c.withdrawCall(a, id)
	}
	c.notify(a, ui.Notification{ID: "ring:over", Kind: "call", Title: "Li Si"})
	if ringScreen(c, a, "ring:over") != nil || c.sysWant[ring] {
		t.Fatalf("call %d of the minute: on the screen %v, ringing %v", voipRingsPerMinute+1, ringScreen(c, a, "ring:over") != nil, c.sysWant[ring])
	}
	if missedNotice(c, a, "Li Si") == nil {
		t.Errorf("no missed-call notice for the call not rung; notifications: %q", notifTitles(c))
	}
	var told []string
	for m, ok := next(a); ok; m, ok = next(a) {
		if m.T == ui.MsgNotifAction {
			told = append(told, m.Value+" "+m.Action)
		}
	}
	if !slices.Equal(told, []string{"ring:over missed"}) {
		t.Errorf("A was told %q, want only that ring:over was missed", told)
	}
	if !strings.Contains(log.String(), "com.test.a: its call ring:over not rung") {
		t.Errorf("the call not rung is not logged:\n%s", log.String())
	}

	c.notify(b, ui.Notification{ID: "ring:1", Kind: "call", Title: "Wang Wu"})
	if ringScreen(c, b, "ring:1") == nil {
		t.Error("A's calls held back B's")
	}
	c.clockSkew += time.Minute
	c.notify(a, ui.Notification{ID: "ring:later", Kind: "call", Title: "Li Si"})
	if ringScreen(c, a, "ring:later") == nil || !c.sysWant[ring] {
		t.Errorf("a minute on, A's call: on the screen %v, ringing %v", ringScreen(c, a, "ring:later") != nil, c.sysWant[ring])
	}
}
