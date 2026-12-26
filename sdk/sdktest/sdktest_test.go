package sdktest

import (
	"log"
	"os"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// What an app sets for its whole process comes back when the test that ran
// it ends: the log's prefix, the app's clock (its offset and zone) and TZ,
// unset again when it was.
func TestNewPutsTheProcessBack(t *testing.T) {
	const there = "America/Mexico_City"
	if _, err := time.LoadLocation(there); err != nil {
		t.Skip(err)
	}
	prefix := log.Prefix()
	t.Cleanup(func() { log.SetPrefix(prefix) })
	log.SetPrefix("before: ")
	ahead := func() time.Duration { return sdk.Now().Sub(time.Now()).Round(time.Minute) }
	for _, tz := range []string{"", "UTC"} {
		t.Run("TZ="+tz, func(t *testing.T) {
			t.Setenv("TZ", tz)
			if tz == "" {
				_ = os.Unsetenv("TZ")
			}
			t.Run("app", func(t *testing.T) {
				t.Setenv("PHONE_APP_ID", "com.example.test")
				a, conn := New(t)
				heard := make(chan struct{}, 1)
				a.OnEvent = func(string, string) { heard <- struct{}{} }
				ran := make(chan struct{})
				go func() {
					_ = a.Run()
					close(ran)
				}()
				shell := wire.New(conn)
				go func() {
					for {
						var m ui.Msg
						if shell.Recv(&m) != nil {
							return
						}
					}
				}()
				t.Cleanup(func() {
					shell.Close()
					select {
					case <-ran:
					case <-time.After(10 * time.Second):
						t.Error("the app's loop did not stop when the Shell closed its connection")
					}
				})
				for _, m := range []ui.Msg{{T: ui.MsgEvent, Event: ui.EventTimeZone, Value: there}, {T: ui.MsgEvent, Event: ui.EventClock, Value: "3600000"}} {
					if err := shell.Send(m); err != nil {
						t.Fatal(err)
					}
					select {
					case <-heard:
					case <-time.After(10 * time.Second):
						t.Fatalf("the app did not hear of %s", m.Event)
					}
				}
				if p, z, tz, d := log.Prefix(), sdk.Zone().String(), os.Getenv("TZ"), ahead(); p != "com.example.test: " || z != there || tz != there || d != time.Hour {
					t.Fatalf("in the app: prefix %q, zone %s, TZ %q, clock %v ahead; want %q, %s, %s, 1h", p, z, tz, d, "com.example.test: ", there, there)
				}
			})
			now, set := os.LookupEnv("TZ")
			if p, d := log.Prefix(), ahead(); p != "before: " || sdk.Zone() != time.Local || d != 0 || now != tz || set != (tz != "") {
				t.Errorf("after the app's test: prefix %q, zone %s, clock %v ahead, TZ %q (set %v); want %q, time.Local, 0, %q (set %v)", p, sdk.Zone(), d, now, set, "before: ", tz, tz != "")
			}
		})
	}
}
