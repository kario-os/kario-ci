package shell

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/account"
	"github.com/kario-os/kario/carddav"
	"github.com/kario-os/kario/hal/rtc"
	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/netclock"
	"github.com/kario-os/kario/netclock/netclocktest"
	"github.com/kario-os/kario/ui"
)

func getErr(t *testing.T, url string) error {
	t.Helper()
	resp, err := http.Get(url)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("%s answered", url)
	}
	return err
}

// The errors of the Shell's own clients (the Kario account, CardDAV, the
// anti-theft lock's check) keep TLS's, so netclock finds a clock behind
// in them (netclock's tests tell it from the network's failures).
func TestClockBehind(t *testing.T) {
	early := getErr(t, netclocktest.NotValidYet(t, http.NotFoundHandler()).URL)
	for _, err := range []error{&account.NetError{Err: early}, &carddav.NetError{Err: early}, fmt.Errorf("antitheft: %w", early)} {
		if !netclock.Behind(err) {
			t.Errorf("not the clock: %v", err)
		}
	}
}

// A phone whose clock is behind (a fresh flash before its first network
// time, an RTC that started over) takes every server's certificate for not
// valid yet: signing in, with a password or a code, says the phone's date
// is wrong, not that the server cannot be reached; a server that is away
// still cannot be reached.
func TestSignInWhenTheClockIsBehind(t *testing.T) {
	at := newAccountTest(t)
	away := at.ts.URL
	at.c.cfg.AccountURL = netclocktest.NotValidYet(t, at.srv).URL
	if _, err := at.call(ui.CapAccountAdd, ui.AccountArgs{Kind: ui.AccountKario, User: acctUser, Password: acctPass}); err == nil || err.Error() != netclock.Text() {
		t.Fatalf("with a password: %v", err)
	}
	if _, err := at.sendCode(acctUser); err == nil || err.Error() != netclock.Text() {
		t.Fatalf("a code: %v", err)
	}
	if len(at.c.accounts.file.Accounts) != 0 {
		t.Fatal("an account kept")
	}
	at.ts.Close()
	at.c.cfg.AccountURL = away
	if _, err := at.sendCode(acctUser); err == nil || err.Error() != tr.T("Cannot reach the Kario account server") {
		t.Fatalf("a server away: %v", err)
	}
}

// A network's time (NITZ) before the image's date is wrong (a network
// sending a default date): it does not set the clock; one after it does.
func TestNITZNeverBeforeTheImage(t *testing.T) {
	c := localeCore(t)
	var logged strings.Builder
	c.log = log.New(&logged, "", 0)
	can, synced, set, write := canSetClock, ntpSynced, setSystemClock, writeRTC
	t.Cleanup(func() { canSetClock, ntpSynced, setSystemClock, writeRTC = can, synced, set, write })
	var got []time.Time
	canSetClock, ntpSynced = func() bool { return true }, func() bool { return false }
	writeRTC = func(time.Time) error { return nil }
	setSystemClock = func(at time.Time, _ string) error { got = append(got, at); return nil }
	now := time.Now().Unix()
	c.cfg.SKU.ImageDate = time.Unix(now+30*86_400, 0)
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if len(got) != 0 || !strings.Contains(logged.String(), "before the image's date") {
		t.Fatalf("a NITZ before the image's date set the clock: %v\n%s", got, logged.String())
	}
	c.cfg.SKU.ImageDate = time.Unix(now-86_400, 0)
	c.syncFromNITZ(&nitz{Time: now + 3600, Received: now})
	if len(got) != 1 || got[0].Unix() < now+3599 {
		t.Fatalf("a NITZ after the image's date: %v", got)
	}
}

// The image's date is read with its sku.json.
func TestSKUImageDate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sku.json"), []byte(`{"id": "oneplus-fajita-t9"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadSKU(dir); err != nil || !s.ImageDate.IsZero() {
		t.Fatalf("without a date: %v %v", s.ImageDate, err)
	}
	if err := os.WriteFile(filepath.Join(dir, rtc.ImageDateFile), []byte("2026-11-30T09:50:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadSKU(dir); err != nil || !s.ImageDate.Equal(time.Date(2026, 11, 30, 9, 50, 0, 0, time.UTC)) {
		t.Fatalf("the image's date: %v %v", s.ImageDate, err)
	}
}

// An account signed in already, its server's certificate not valid yet by
// the clock: Settings says the phone's date is wrong; the log has TLS's
// own words.
func TestAccountSyncWhenTheClockIsBehind(t *testing.T) {
	at := newAccountTest(t)
	at.signIn()
	r := at.record()
	srv := netclocktest.NotValidYet(t, at.srv)
	r.Server = strings.Replace(r.Server, at.ts.URL, srv.URL, 1)
	for _, b := range r.Books {
		b.Book.URL = strings.Replace(b.Book.URL, at.ts.URL, srv.URL, 1)
	}
	at.ts.Close()
	at.c.accountsDue()
	at.synced()
	if v := at.view(); r.Problem != problemClock || v.State != ui.AccountFailed || v.Error != netclock.Text() {
		t.Fatalf("problem %q, the view %+v", r.Problem, v)
	}
	if !strings.Contains(at.log.String(), "not yet valid") {
		t.Errorf("the log:\n%s", at.log.String())
	}
}

// A phone whose clock is behind takes the network location service's
// certificate for not valid yet: Settings › Location's row for the service
// says the phone's date is wrong, not TLS's error, which the log keeps;
// once the service answers, the row says nothing. What assisted the
// receiver says it too when the assistance data failed for the clock.
func TestLocationWhenTheClockIsBehind(t *testing.T) {
	maps := locApp("com.example.maps")
	lt := newLocTest(t, maps)
	var logged syncBuffer
	lt.c.log = log.New(&logged, "", 0)
	geo := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"location": {"lat": 22.5431, "lng": 114.0579}, "accuracy": 30}`)
	})
	lt.withNet()
	locator := func(url string) *location.Locator {
		return &location.Locator{Provider: &location.HTTPProvider{URL: url + "/v1/geolocate"}, Path: filepath.Join(lt.c.cfg.StateDir, "netloc.json")}
	}
	lt.c.loc.net.loc, lt.c.loc.net.kind = locator(netclocktest.NotValidYet(t, geo).URL), "http"
	lt.grant(maps, "granted")
	lt.c.fg = maps
	lt.req(maps, ui.CapLocationGet, nil)
	lt.lookup()
	if v := lt.c.locationView()["network"].(map[string]any); v["error"] != netclock.Text() || !strings.Contains(logged.String(), "not yet valid") {
		t.Errorf("the row %v; the log:\n%s", v, logged.String())
	}
	up := httptest.NewServer(geo)
	t.Cleanup(up.Close)
	lt.c.loc.net.loc = locator(up.URL)
	lt.lookup()
	if l := lt.located(maps); l.Source != ui.LocationSourceNetwork {
		t.Fatalf("%+v", l)
	}
	if v := lt.c.locationView()["network"].(map[string]any); v["error"] != "" {
		t.Fatalf("the row once the service answered: %v", v)
	}

	mm := &location.ModemManager{}
	lt.c.locAssist(mm)
	tlsSaid := "assistance data: xtra.example.net: tls: failed to verify certificate: x509: certificate has expired or is not yet valid"
	mm.Assisted(location.Assist{Modem: "/m/0", Err: tlsSaid, ClockBehind: true})
	lt.pump("the assistance", func() bool { return lt.c.loc.assist != nil })
	if a := lt.c.locationView()["assistance"].(*location.Assist); a.Err != netclock.Text() || !strings.Contains(logged.String(), tlsSaid) {
		t.Errorf("%+v; the log:\n%s", a, logged.String())
	}
}
