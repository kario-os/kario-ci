package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/sdk/sdktest"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// diskFull makes the app's writes fail for want of space, as on a full
// disk. writeFile is wrapped once, before any test starts an app.
var diskFull atomic.Bool

func init() {
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if diskFull.Load() {
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
}

// fakeShell plays the Shell for the app: location.get is refused while the
// app is not on the screen (fg), as the broker refuses it, and answered
// with fix once it is, or refused with fail; location.watch is refused
// with watchFail; storage.full is answered with full (asked counts it), or
// refused with fullErr. pages are the pages the app sent, in order, toasts
// its toasts; data is the app's data directory. late, when set, holds a
// refusal for not being on the screen back until it is closed, so the
// test's next message reaches the app first.
type fakeShell struct {
	t         *testing.T
	shell     *wire.Conn
	mu        sync.Mutex
	fg        bool
	fix       ui.Location
	fail      string
	watchFail string
	full      ui.StorageFullRes
	fullErr   string
	asked     int
	data      string
	gets      int
	pages     []ui.Screen
	toasts    []string
	late      chan struct{}
}

// startWeather starts the app against f, in the background unless f.fg.
func startWeather(t *testing.T, f *fakeShell) {
	t.Helper()
	f.t = t
	t.Setenv("PHONE_DATA_DIR", f.data)
	a, shell := sdktest.New(t)
	f.shell = wire.New(shell)
	t.Cleanup(func() { f.shell.Close() })
	newWeather(a)
	go a.Run()
	go f.serve()
	if err := f.shell.Send(ui.Msg{T: ui.MsgStart}); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeShell) serve() {
	for {
		var m ui.Msg
		if f.shell.Recv(&m) != nil {
			return
		}
		switch {
		case m.T == ui.MsgReq:
			f.answer(m)
		case m.T == ui.MsgToast:
			f.mu.Lock()
			f.toasts = append(f.toasts, m.Text)
			f.mu.Unlock()
		case m.Screen != nil:
			f.mu.Lock()
			f.pages = append(f.pages, *m.Screen)
			f.mu.Unlock()
		}
	}
}

func (f *fakeShell) answer(m ui.Msg) {
	f.mu.Lock()
	var v any = map[string]bool{"ok": true}
	res := ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true}
	switch m.Cap {
	case ui.CapAppSettings:
		v = map[string]any{}
	case ui.CapLocationGet:
		f.gets++
		v = f.fix
		switch {
		case !f.fg:
			res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: ui.ErrLocationBackground}
		case f.fail != "":
			res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.fail}
		}
	case ui.CapLocationWatch:
		if f.watchFail != "" {
			res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.watchFail}
		}
	case ui.CapStorageFull:
		f.asked++
		v = f.full
		if f.fullErr != "" {
			res = ui.Msg{T: ui.MsgRes, Req: m.Req, Err: f.fullErr}
		}
	}
	if res.OK {
		res.Data, _ = json.Marshal(v)
	}
	if late := f.late; late != nil && res.Err == ui.ErrLocationBackground {
		f.mu.Unlock()
		<-late
		_ = f.shell.Send(res)
		return
	}
	// Sent under mu, as the Shell sends an answer on its loop: a test that
	// changes fg and then sends a message has the answer decided before
	// the change ahead of its message.
	_ = f.shell.Send(res)
	f.mu.Unlock()
}

// waitTitle waits for a page whose title line (the place) is text.
func (f *fakeShell) waitTitle(text string) {
	f.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		ok := slices.ContainsFunc(f.pages, func(s ui.Screen) bool {
			return len(s.Body) > 0 && s.Body[0].Text == text
		})
		f.mu.Unlock()
		if ok {
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t.Fatalf("no page for %q (%d location requests, %d pages)", text, f.gets, len(f.pages))
}

// shows: s has text among its nodes' texts and titles.
func shows(s ui.Screen, text string) bool {
	return slices.ContainsFunc(s.Body, func(n ui.Node) bool { return n.Text == text || n.Title == text })
}

// waitPage waits for a page with id that shows every one of texts; it is
// the last such page.
func (f *fakeShell) waitPage(id string, texts ...string) ui.Screen {
	f.t.Helper()
	return f.waitFor(id, fmt.Sprintf("%q", texts), func(s ui.Screen) bool {
		for _, want := range texts {
			if !shows(s, want) {
				return false
			}
		}
		return true
	})
}

// waitFor waits for a page with id that has what has; it is the last such
// page.
func (f *fakeShell) waitFor(id, what string, ok func(ui.Screen) bool) ui.Screen {
	f.t.Helper()
	has := func(s ui.Screen) bool { return s.ID == id && ok(s) }
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		for i := len(f.pages) - 1; i >= 0; i-- {
			if s := f.pages[i]; has(s) {
				f.mu.Unlock()
				return s
			}
		}
		f.mu.Unlock()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var last ui.Screen
	if len(f.pages) > 0 {
		last = f.pages[len(f.pages)-1]
	}
	f.t.Fatalf("no page %s with %s; the last: %+v", id, what, last)
	return ui.Screen{}
}

func (f *fakeShell) act(screen, node, action string, fields map[string]string) {
	f.t.Helper()
	if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: screen, Node: node, Action: action, Fields: fields}); err != nil {
		f.t.Fatal(err)
	}
}

// Without a fix the page says why, in words, and offers a city instead of
// a bare "not located": the receiver's timeout, location off, no way at
// all, not allowed.
func TestSaysWhyNotLocated(t *testing.T) {
	for fail, want := range map[string]string{
		ui.ErrLocationTimeout + " (modemmanager: the modem's GPS sent no NMEA in 30s)": "No fix in time: outdoors the first satellite fix can take a few minutes, indoors there may be none",
		ui.ErrLocationOff:           "Location is off in Settings",
		ui.ErrLocationUnavailable:   "This phone has no way to find where it is",
		"permission denied by user": "Weather is not allowed your location",
	} {
		f := &fakeShell{fg: true, fail: fail, data: t.TempDir()}
		startWeather(t, f)
		f.waitPage("main", tr.T("%s (not located)", tr.T("Beijing")), tr.T(want), tr.T("Or choose a city from the menu"))
	}
}

// A city by name: typed (a part of it is enough when only one city has
// it), or picked from the list when several have it; the forecast stays on
// it, with no location asked for, also after the app starts again, until
// the user goes back to their location.
func TestCityByName(t *testing.T) {
	data := t.TempDir()
	f := &fakeShell{fg: true, fail: ui.ErrLocationTimeout, data: data}
	startWeather(t, f)
	f.waitPage("main", tr.T("Or choose a city from the menu"))
	f.act("main", "", "city", nil)
	f.waitPage("city", tr.T("Use my location"), tr.T("Taipei"))
	f.act("city", "name", "find", map[string]string{"name": "Atlantis"})
	f.waitPage("city", tr.T("No city called “%s” here; pick one below", "Atlantis"), tr.T("Taipei"))
	f.act("city", "name", "find", map[string]string{"name": "Sh"})
	if s := f.waitFor("city", "the search Sh", func(s ui.Screen) bool { return s.Body[0].Value == "Sh" }); !shows(s, tr.T("Shanghai")) || !shows(s, tr.T("Shenzhen")) ||
		shows(s, tr.T("Beijing")) || shows(s, tr.T("No city called “%s” here; pick one below", "Sh")) {
		t.Fatalf("found for Sh: %+v", s.Body)
	}
	f.act("city", "c:Shenzhen", "choose", nil)
	f.waitPage("main", tr.T("Shenzhen"), tr.T("The city you chose"))
	f.act("main", "", "city", nil)
	f.act("city", "name", "find", map[string]string{"name": " hong-kong "})
	f.waitPage("main", tr.T("Hong Kong"), tr.T("The city you chose"))
	if raw, err := os.ReadFile(data + "/city.json"); err != nil || string(raw) != `{"city":"Hong Kong"}` {
		t.Fatalf("kept: %q %v", raw, err)
	}
	f.mu.Lock()
	gets := f.gets
	f.mu.Unlock()
	f.act("main", "", "refresh", nil)

	again := &fakeShell{fg: true, fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}, data: data}
	startWeather(t, again)
	again.waitPage("main", tr.T("Hong Kong"), tr.T("The city you chose"))
	if err := again.shell.Send(ui.Msg{T: ui.MsgEvent, Event: "job", Value: "refresh"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	again.mu.Lock()
	n := again.gets
	again.mu.Unlock()
	f.mu.Lock()
	more := f.gets - gets
	f.mu.Unlock()
	if n != 0 || more != 0 {
		t.Fatalf("the location asked for with a city chosen: %d after the restart, %d on refresh", n, more)
	}
	again.act("main", "", "city", nil)
	again.act("city", "here", "choose", nil)
	again.waitTitle(tr.T("Shanghai"))
	if raw, _ := os.ReadFile(data + "/city.json"); string(raw) != `{"city":""}` {
		t.Fatalf("kept: %q", raw)
	}
}

// A city the full disk did not let the app keep has the system say so
// (storage.full): its sentence, nothing more once its dialog said it, the
// app's own sentence where the system cannot say; the forecast stays on
// the city. Once there is room the next choice is kept. Before, the error
// went to the log only.
func TestCityNotKeptStorageFull(t *testing.T) {
	const said = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again."
	own := tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again.")
	data := t.TempDir()
	diskFull.Store(true)
	t.Cleanup(func() { diskFull.Store(false) })
	f := &fakeShell{fg: true, fail: ui.ErrLocationTimeout, data: data, full: ui.StorageFullRes{Text: said}}
	startWeather(t, f)
	f.waitPage("main", tr.T("Or choose a city from the menu"))
	choose := func(city string, set func()) {
		t.Helper()
		f.mu.Lock()
		set()
		f.mu.Unlock()
		f.act("main", "", "city", nil)
		f.act("city", "c:"+city, "choose", nil)
		f.waitPage("main", tr.T(city), tr.T("The city you chose"))
	}
	choose("Shenzhen", func() {})
	choose("Hong Kong", func() { f.full = ui.StorageFullRes{Shown: true, Text: said} })
	choose("Taipei", func() { f.fullErr = `unknown capability "storage.full"` })
	diskFull.Store(false)
	choose("Wuhan", func() {})
	f.mu.Lock()
	toasts, asked := slices.Clone(f.toasts), f.asked
	f.mu.Unlock()
	if want := []string{said, own}; !slices.Equal(toasts, want) || asked != 3 {
		t.Errorf("toasts %q, want %q; storage.full asked %d times, want 3", toasts, want, asked)
	}
	if raw, err := os.ReadFile(data + "/city.json"); err != nil || string(raw) != `{"city":"Wuhan"}` {
		t.Fatalf("kept: %q %v", raw, err)
	}
}

func TestFindCities(t *testing.T) {
	for q, want := range map[string][]string{
		"beijing": {"Beijing"}, "BEI": {"Beijing"}, "xian": {"Xi'an"}, "Hong Kong": {"Hong Kong"}, "shan": {"Shanghai"},
		"sh": {"Shanghai", "Shenzhen"}, tr.T("Chongqing"): {"Chongqing"}, "": nil, "  ": nil, "zz": nil,
	} {
		var got []string
		for _, c := range findCities(q) {
			got = append(got, c.name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}
}

// The messages that reach tr.T through a variable, which
// scripts/i18n-check.py does not see, are in every catalog.
func TestMessagesThroughVariablesTranslated(t *testing.T) {
	msgs := slices.Clone(conditions)
	for _, c := range cities {
		msgs = append(msgs, c.name)
	}
	if lack := i18n.Lacking(localeFS, msgs...); len(lack) > 0 {
		t.Errorf("no translation: %q", lack)
	}
}

// My location says in words why the watch was refused.
func TestHereSaysWhy(t *testing.T) {
	f := &fakeShell{fg: true, fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}, watchFail: ui.ErrLocationOff, data: t.TempDir()}
	startWeather(t, f)
	f.waitTitle(tr.T("Shanghai"))
	f.act("main", "", "here", nil)
	f.waitPage("here", tr.T("No location: %s", tr.T("Location is off in Settings")))
}

// Started in the background (its refresh job wakes it), the app is refused
// the location; once on the screen it asks for it again instead of staying
// "not located" until the user refreshes.
func TestLocatesOnceOnScreenAfterBackgroundStart(t *testing.T) {
	f := &fakeShell{fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}}
	startWeather(t, f)
	f.waitTitle(tr.T("%s (not located)", tr.T("Beijing")))
	f.mu.Lock()
	f.fg = true
	f.mu.Unlock()
	if err := f.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground}); err != nil {
		t.Fatal(err)
	}
	f.waitTitle(tr.T("Shanghai"))
}

// The refusal can reach the app after it is on the screen again: the Shell
// sends the two in order, but the SDK runs an answer's callback after the
// messages that came behind it. The app asks again then.
func TestLocatesWhenTheRefusalComesAfterTheForeground(t *testing.T) {
	f := &fakeShell{fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}, late: make(chan struct{})}
	startWeather(t, f)
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		n := f.gets
		f.fg = n > 0
		f.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no location request")
		}
	}
	if err := f.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground}); err != nil {
		t.Fatal(err)
	}
	close(f.late)
	f.waitTitle(tr.T("Shanghai"))
}

// Refresh turns the page's spinner at once, while the location is looked
// up, and stops it with the answer.
func TestRefreshShowsAtOnce(t *testing.T) {
	f := &fakeShell{fg: true, fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}}
	startWeather(t, f)
	f.waitTitle(tr.T("Shanghai"))
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	n := len(f.pages)
	f.mu.Unlock()
	if err := f.shell.Send(ui.Msg{T: ui.MsgAction, ScreenID: "main", Action: "refresh"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		pages := slices.Clone(f.pages[n:])
		f.mu.Unlock()
		if len(pages) >= 2 {
			if !pages[0].Busy || pages[len(pages)-1].Busy {
				t.Fatalf("refresh: busy %v then %v", pages[0].Busy, pages[len(pages)-1].Busy)
			}
			return
		}
	}
	t.Fatal("refresh: the page did not change twice")
}

// Started on the screen, the app locates once; coming back to the screen
// does not ask again.
func TestLocatesOnceWhenStartedOnScreen(t *testing.T) {
	f := &fakeShell{fg: true, fix: ui.Location{Lat: 31.2304, Lon: 121.4737, AccuracyM: 10}}
	startWeather(t, f)
	f.waitTitle(tr.T("Shanghai"))
	if err := f.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground}); err != nil {
		t.Fatal(err)
	}
	if err := f.shell.Send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateForeground}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gets != 1 {
		t.Fatalf("%d location requests, want 1", f.gets)
	}
}
