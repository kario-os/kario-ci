package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The stored times Settings shows follow the Shell's time zone event: the
// SDK keeps the zone in force (sdk.Zone) and leaves time.Local as it was at
// the start. The zone and TZ come back when the test ends (sdktest.New).
func TestTimesFollowTheZoneEvent(t *testing.T) {
	at := time.Date(2025, 11, 20, 1, 30, 0, 0, time.UTC)
	saved := hsState.HotspotState
	t.Cleanup(func() { hsState.HotspotState = saved })
	f := newShownFirst(t)
	f.do(func() {
		if err := json.Unmarshal([]byte(`{"crashes":[{"time":"`+at.Format(time.RFC3339)+`","name":"Notes","reason":"panic"}]}`), &f.p.s); err != nil {
			t.Error(err)
		}
		hsState.Devices = []ui.HotspotDevice{{MAC: "02:4b:41:52:48:01", Since: at.Unix()}}
	})
	send := func(m ui.Msg) {
		if err := f.shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	page := func(id string) ui.Screen {
		t.Helper()
		for end := time.After(2 * time.Second); ; {
			select {
			case s := <-f.pages:
				if s.ID == id {
					return s
				}
			case <-end:
				t.Fatalf("no %s page", id)
			}
		}
	}
	for _, z := range []string{"America/New_York", "Asia/Shanghai"} {
		loc, err := time.LoadLocation(z)
		if err != nil {
			t.Skip(err)
		}
		minute, day := at.In(loc).Format("01-02 15:04"), at.In(loc).Format("01-02")
		send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTimeZone, Value: z})
		send(ui.Msg{T: ui.MsgAction, ScreenID: "about", Action: "crashes"})
		f.shows("crashes", "c0", minute, "in "+z+" the crash")
		send(ui.Msg{T: ui.MsgPopped, ScreenID: "crashes"})

		send(ui.Msg{T: ui.MsgAction, ScreenID: "root", Node: "perms", Action: ui.ActionOpen})
		f.answer(f.req(ui.CapPermList), []ui.PermEntry{{App: "notes", Name: "Notes", Perm: ui.PermCamera, Label: "Camera",
			State: "granted", LastUsed: at.UnixMilli(), Uses: 3, Reset: at.UnixMilli()}}, "")
		perm := node(page("perms"), "notes/camera").Subtitle
		send(ui.Msg{T: ui.MsgPopped, ScreenID: "perms"})
		for _, want := range []string{"Last used " + minute + " ·", "taken back on " + day} {
			if !strings.Contains(perm, want) {
				t.Errorf("in %s the grant's line is %q, want %q in it", z, perm, want)
			}
		}

		var got [4]string
		f.do(func() {
			got = [4]string{when(at.UnixMilli()), switchEnded(&ui.SwitchSummary{At: at.Unix(), Ended: ui.SwitchEndedDone}),
				acctStatus(ui.Account{State: ui.AccountFailed, NextSync: at.Unix()}), node(f.p.hotspotDevicesScreen(), "hd:02:4b:41:52:48:01").Subtitle}
		})
		hm := at.In(loc).Format("15:04")
		want := [4]string{minute, "Finished · started " + minute, "Not synced; trying again at " + hm, "02:4b:41:52:48:01 · since " + hm}
		if got != want {
			t.Errorf("in %s (location request, switch log, account, hotspot device):\n got %q\nwant %q", z, got, want)
		}
	}
}
