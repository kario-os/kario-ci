package main

import (
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// The times the app shows follow the Shell's time zone event: the SDK keeps
// the zone in force (sdk.Zone) and leaves time.Local as it was at the start.
func TestTimesFollowTheZoneEvent(t *testing.T) {
	at := time.Date(2026, 11, 20, 1, 30, 0, 0, time.UTC).Unix()
	f := &fakeShell{alerts: []ui.SMSAlert{{ID: "al1", Level: ui.AlertExtreme, Text: "Flood warning", At: at}}}
	startMessages(t, f)
	// Asia/Shanghai last: the SDK's zone outlives the test, and
	// TestDraftsAndScheduled reads its times in that zone.
	for _, z := range []string{"America/New_York", "Asia/Shanghai"} {
		loc, err := time.LoadLocation(z)
		if err != nil {
			t.Skip(err)
		}
		f.send(ui.Msg{T: ui.MsgEvent, Event: ui.EventTimeZone, Value: z})
		s := f.do(action("list", "", "alerts", ""), "alerts")
		if want := time.Unix(at, 0).In(loc).Format("01-02 15:04"); len(s.Body) == 0 || s.Body[0].Trailing != want {
			t.Errorf("in %s the alert's time is %+v, want %q", z, s.Body, want)
		}
		f.send(ui.Msg{T: ui.MsgPopped, ScreenID: "alerts"})
	}
}
