package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	cv "github.com/kario-os/kario/canvas"
	halpower "github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// outerCore is a flip with its lid shut and the LS013B7DH05 outside, on
// CMCC with three bars and the battery at 82%, at 09:41 on Monday 14
// December 2026, in Simplified Chinese.
func outerCore(t *testing.T) *Core {
	t.Helper()
	lang := i18n.Lang()
	i18n.SetLang(i18n.SimplifiedChinese)
	t.Cleanup(func() { i18n.SetLang(lang) })
	c, _ := nightCore(t, SKU{ID: "test-flip", Lid: "Lid", Outer: simOuter})
	c.locale.zone.Store(time.FixedZone("CST", 8*3600))
	moveTo(c, time.Date(2026, 12, 14, 9, 41, 30, 0, c.zone()))
	c.tel = &telStatus{Registered: true, Operator: "CMCC", Signal: 3, Sim: "ready"}
	c.lid.shut = true
	return c
}

// outerPicture is what the headless outer display shows once the Shell
// sent it what changed: its 18 x 10 cells, each row between bars.
func outerPicture(t *testing.T, c *Core) string {
	t.Helper()
	c.outerUpdate()
	can := c.RenderOuter()
	if can == nil {
		t.Fatal("no outer display")
	}
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(can.Plain(), "\n"), "\n") {
		b.WriteString("|" + l + strings.Repeat(" ", can.W-cv.StringWidth(l)) + "|\n")
	}
	return b.String()
}

// outerPanel stands for a renderer's outer display: it keeps the frames the
// Shell sends it and, with answers, answers each as drawn, from a goroutine
// of its own as a renderer's answer comes.
type outerPanel struct {
	c       *Core
	answers bool
	mu      sync.Mutex
	got     []OuterFrame
}

func (p *outerPanel) Write(b []byte) (int, error) {
	var m outerMsg
	if json.Unmarshal(b, &m) == nil && m.T == "outer" {
		p.mu.Lock()
		p.got = append(p.got, m.OuterFrame)
		p.mu.Unlock()
		if p.answers {
			n := m.N
			go p.c.Post(func() { p.c.outerDrawn(n, "") })
		}
	}
	return len(b), nil
}

func (p *outerPanel) frames() []OuterFrame {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.got)
}

// outerGUI is a renderer with features that draws the outer display on p.
func outerGUI(c *Core, p *outerPanel, features ...string) *GUI {
	return &GUI{c: c, done: make(chan struct{}), enc: json.NewEncoder(p), info: RendererInfo{Features: features}}
}

// outerRinging has call ring, as the Shell has an incoming call ring.
func outerRinging(c *Core, call ui.TelCall) overlay {
	o := &cellIncomingOverlay{call: call, at: time.Now()}
	c.overlays = append(c.overlays, o)
	c.sysWant = map[string]bool{"ring:" + call.ID: true}
	return o
}

// outerCase is a state set up on outerCore, and the name of its picture,
// testdata/outer/<state>.txt.
type outerCase struct {
	state string
	setup func(c *Core)
}

// outerPictures checks what the headless outer display shows in each
// state against its picture.
func outerPictures(t *testing.T, cases []outerCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join("testdata", "outer", tc.state+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			c := outerCore(t)
			tc.setup(c)
			if got := outerPicture(t, c); got != string(want) {
				t.Errorf("the outer display shows\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// drillAlert is a national alert's text, a drill's: 60 characters.
const drillAlert = "\u56fd\u5bb6\u7ea7\u6f14\u7ec3\uff1a\u8fd9\u662f\u4e00\u6761\u6d4b\u8bd5\u8b66\u62a5\uff0c\u65e0\u9700\u91c7\u53d6\u884c\u52a8\u3002" +
	"\u4eca\u5929\u4e0b\u5348\u4e09\u70b9\u81f3\u56db\u70b9\uff0c\u672c\u5e02\u5c06\u8fdb\u884c\u9632\u7a7a\u8b66\u62a5\u8bd5\u9e23\uff0c" +
	"\u8bf7\u4fdd\u6301\u51b7\u9759\uff0c\u542c\u5230\u8b66\u62a5\u540e\u4e0d\u5fc5\u60ca\u614c\u3002"

// What the outer display shows in each state, as the headless outer display
// draws it at the LS013B7DH05's 144 x 168 (18 x 10 cells of 8 x 16),
// testdata/outer/<state>.txt: with the lid shut the status, the time and
// the date; the notifications counted, never what they say; charging, the
// next alarm, what plays; a call ringing, with who calls and what opening
// the lid and the power key do; the call going on; an alarm ringing; an
// emergency alert, its level over its text (on every row under it, as
// TestOuterWrapsAsOnThePhone has); nothing with the lid open. Before, the
// Shell sent the outer display nothing, and later no alert.
func TestOuterPictures(t *testing.T) {
	lisi := ui.TelCall{ID: "c1", Number: "13800000002", Name: "Li Si", Dir: "in", State: "incoming"}
	dialer := &App{M: &Manifest{ID: appDialer, Name: "Phone"}}
	messages := &App{M: &Manifest{ID: appMessages, Name: "Messages"}}
	parcel := &App{M: &Manifest{ID: "com.test.parcel", Name: "Parcels"}}
	outerPictures(t, []outerCase{
		{"idle", func(c *Core) {}},
		{"notifications", func(c *Core) {
			c.powerOverride = &Power{Level: 82, Charging: true}
			c.notifs = []*notif{
				{app: dialer, n: ui.Notification{ID: "missed:13800000002", Title: "Missed call", Body: "Li Si"}},
				{app: dialer, n: ui.Notification{ID: "missed:13800000003", Title: "Missed call", Body: "Wang Wu"}},
				{app: messages, n: ui.Notification{ID: "sms:1", Title: "Zhang San", Body: "See you tonight"}},
				{app: parcel, n: ui.Notification{ID: "p1", Title: "Your parcel came", Body: "Code 1234"}},
				{app: parcel, n: ui.Notification{ID: "p2", Title: "On its way"}, ongoing: true},
			}
			c.alarms.list = []*alarmEntry{{Alarm: ui.Alarm{ID: "a1", Time: "07:00", Label: "Wake up", On: true},
				Next: time.Date(2026, 12, 15, 7, 0, 0, 0, c.zone())}}
		}},
		{"music", func(c *Core) {
			c.powerOverride = &Power{Level: 100, Charging: true}
			c.streams = map[string]audio.Stream{"s1": {ID: "s1", App: "com.test.music", Name: "Sunny Day", Category: audio.Media, State: ui.PlayPlaying}}
		}},
		{"ring", func(c *Core) {
			outerRinging(c, lisi)
			c.powerKey = true
		}},
		{"ring-silenced", func(c *Core) {
			o := outerRinging(c, lisi)
			c.silenced = map[string]bool{"ring:c1": true}
			c.lid.hushed = []overlay{o}
			c.powerKey = true
		}},
		{"ring-unknown", func(c *Core) { outerRinging(c, ui.TelCall{ID: "c4", Dir: "in", State: "incoming"}) }},
		{"video-ring", func(c *Core) {
			chat := &App{M: &Manifest{ID: "com.test.chat", Name: "Chat"}}
			c.overlays = append(c.overlays, &incomingOverlay{app: chat, n: ui.Notification{ID: "v1", Title: "Wang Wu"}, at: time.Now()})
		}},
		{"call", func(c *Core) {
			c.cells = map[string]ui.TelCall{"c2": {ID: "c2", Number: "13800000002", Name: "Li Si", Dir: "out", State: "dialing"}}
		}},
		{"alarm", func(c *Core) {
			c.overlays = append(c.overlays, &alarmOverlay{entry: &alarmEntry{Alarm: ui.Alarm{ID: "a1", Time: "07:00", Label: "Wake up", On: true}}, at: time.Now()})
			c.powerKey = true
		}},
		{"alert", func(c *Core) {
			c.overlays = append(c.overlays, &alertOverlay{alert: ui.SMSAlert{ID: "cb1", Level: ui.AlertPresidential, Text: drillAlert}, at: time.Now()})
			c.powerKey = true
		}},
		{"airplane", func(c *Core) { c.settings.Airplane = true }},
		{"lid-open", func(c *Core) {
			c.lid.shut = false
			outerRinging(c, lisi)
		}},
	})
}

// The headless outer display lays the system's own text (wrap) out as
// phone-paint's outer.rs does, in cells, so that the selftest shows what
// the phone does: who calls on up to two rows, broken between words or
// beside a Han character but never inside a number (a number longer than
// a row takes one, cut in its middle with its end kept); a name too long
// for two rows keeps its first row whole and its end, the second row cut
// in its middle; an alert's text on every row under its title and a Clock
// alarm's label on every row above the line under it, the last ending in
// "…" where they are not enough. Who calls in an app's call stays on one
// row, cut in its middle with its end kept. An empty detail takes no row.
// Before, each was one row cut at its end.
func TestOuterWrapsAsOnThePhone(t *testing.T) {
	const (
		uyghur  = "\u963f\u535c\u675c\u70ed\u5408\u66fc\u00b7\u4e70\u4e70\u63d0\u4f9d\u660e\u00b7\u827e\u5219\u5b5c"
		spanish = "Juan Carlos Fern\u00e1ndez de la Sant\u00edsima Trinidad"
	)
	contact := func(name, number string) func(c *Core) {
		return func(c *Core) {
			outerRinging(c, ui.TelCall{ID: "c1", Number: number, Name: name, Dir: "in", State: "incoming"})
		}
	}
	outerPictures(t, []outerCase{
		{"ring-han-name", contact(uyghur, "13800000002")},
		{"ring-latin-name", contact(spanish, "13800000002")},
		{"ring-number", contact("Kario Hotline 400 820 8820", "4008208820")},
		{"call-long-number", func(c *Core) {
			c.cells = map[string]ui.TelCall{"c2": {ID: "c2", Number: "4008208820,,123456#,,7890#", Dir: "out", State: "dialing"}}
		}},
		{"alert-long", func(c *Core) {
			c.overlays = append(c.overlays, &alertOverlay{alert: ui.SMSAlert{ID: "cb1", Level: ui.AlertPresidential, Text: drillAlert + drillAlert}, at: time.Now()})
		}},
		{"alarm-label", func(c *Core) {
			c.overlays = append(c.overlays, &alarmOverlay{entry: &alarmEntry{App: appClock, Alarm: ui.Alarm{ID: "a1", Time: "07:00",
				Label: "Take the blue pills with breakfast, then call Mom about Sunday lunch", On: true}}, at: time.Now()})
			c.powerKey = true
		}},
		{"video-ring-long-name", func(c *Core) {
			chat := &App{M: &Manifest{ID: "com.test.chat", Name: "Chat"}}
			c.overlays = append(c.overlays, &incomingOverlay{app: chat, n: ui.Notification{ID: "v1", Title: spanish}, at: time.Now()})
		}},
	})
}

// The headless outer display centres and cuts a row by the cells Text
// fills: who calls named with an emoji family (U+1F469 U+200D U+1F469
// U+200D U+1F467, six cells) stands in the middle of its row, and a line of
// four skin-toned thumbs, a cell more than the row after "Team", loses the
// last for a "…". Before, each sequence counted two cells: the name stood
// two cells right of the middle and the line was clipped at the row's end,
// a thumb without its skin tone and no "…".
func TestOuterCentresEmojiSequencesAsDrawn(t *testing.T) {
	can := cv.New(18, 10, cv.Style{})
	drawOuter(can, OuterFrame{Mode: outerRing, Head: "Call", Title: "Lily \U0001F469\u200d\U0001F469\u200d\U0001F467", Wrap: true,
		Lines: []string{"Team" + strings.Repeat("\U0001F44D\U0001F3FD", 4)}})
	rows := strings.Split(can.Plain(), "\n")
	for _, c := range []struct {
		y    int
		want string
	}{
		{2, "       Call"},
		{3, "   Lily \U0001F469\U0001F469\U0001F467"},
		{5, "Team" + strings.Repeat("\U0001F44D\U0001F3FD", 3) + "\u2026"},
	} {
		if rows[c.y] != c.want {
			t.Errorf("row %d: got %q, want %q", c.y, rows[c.y], c.want)
		}
	}
}

// The headless outer display centres and cuts a row holding a tab by the
// cell Text draws for it, a space: "Ann\tLee", seven cells, stands in the
// middle of its row, and a line a cell longer than the row ends in "…".
// Before, the tab measured no cell: the name stood a cell right of the
// middle and the line was clipped at the row's end, with no "…".
func TestOuterCentresATabAsDrawn(t *testing.T) {
	can := cv.New(18, 10, cv.Style{})
	drawOuter(can, OuterFrame{Mode: outerRing, Head: "Ann\tLee", Lines: []string{"Lunch\tat noon today"}})
	rows := strings.Split(can.Plain(), "\n")
	for _, c := range []struct {
		y    int
		want string
	}{
		{2, "     Ann Lee"},
		{4, "Lunch at noon tod\u2026"},
	} {
		if rows[c.y] != c.want {
			t.Errorf("row %d: got %q, want %q", c.y, rows[c.y], c.want)
		}
	}
}

// What an app gives the outer display for a row (who calls in its call,
// its notification's text) is sent on one line: each run of line breaks
// and tabs a space, CR and the other control characters left out. An
// alert's text, which the display wraps, keeps its line breaks. Before,
// the frame carried them as the app sent them.
func TestOuterSendsAnAppsRowOnOneLine(t *testing.T) {
	chat := &App{M: &Manifest{ID: "com.test.chat", Name: "Chat"}}
	c := outerCore(t)
	c.overlays = append(c.overlays, &incomingOverlay{app: chat, n: ui.Notification{ID: "v1", Title: "Ann\r\nLee", Body: "Video\tcall\x07"}, at: time.Now()})
	pic := outerPicture(t, c)
	if f := c.outer.shown; f.Title != "Ann Lee" || f.Head != "Video call" {
		t.Errorf("sent title %q, head %q", f.Title, f.Head)
	}
	if !strings.Contains(pic, "|    Video call    |\n") || !strings.Contains(pic, "|     Ann Lee      |\n") {
		t.Errorf("shown:\n%s", pic)
	}
	alert := "Drill.\nNo action needed."
	c.overlays = []overlay{&alertOverlay{alert: ui.SMSAlert{ID: "cb1", Level: ui.AlertPresidential, Text: alert}, at: time.Now()}}
	c.outerUpdate()
	if f := c.outer.shown; f.Detail != alert {
		t.Errorf("an alert's text sent as %q", f.Detail)
	}
}

// The outer frame says when its title and detail are the system's own text,
// which the renderer may wrap to show it whole (wrap): who calls as
// Contacts names them or their number, ringing or in the call; the label of
// Clock's alarm; an emergency alert, sent as an alarm (its level the title,
// its text the detail, no head). Who calls in an app's call, the app's name
// and another app's alarm's label are the apps' and are not: the renderer
// keeps each on one line. Before, no frame said wrap and the alert was not
// sent.
func TestOuterWrapsOnlyTheSystemsText(t *testing.T) {
	chat := &App{M: &Manifest{ID: "com.test.chat", Name: "Chat"}}
	alarm := func(app string) overlay {
		return &alarmOverlay{entry: &alarmEntry{App: app, Alarm: ui.Alarm{ID: "a1", Time: "07:00", Label: "Take the blue pills with breakfast", On: true}}, at: time.Now()}
	}
	sent := func(c *Core) map[string]any {
		t.Helper()
		raw, err := json.Marshal(c.outerFrame())
		if err != nil {
			t.Fatal(err)
		}
		var f map[string]any
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	for _, tc := range []struct {
		what  string
		setup func(c *Core)
		wrap  bool
	}{
		{"a call ringing from a contact", func(c *Core) {
			c.overlays = append(c.overlays, &cellIncomingOverlay{call: ui.TelCall{ID: "c1", Number: "13800000002", Name: "Li Si", Dir: "in", State: "incoming"}, at: time.Now()})
		}, true},
		{"a call ringing from a number", func(c *Core) {
			c.overlays = append(c.overlays, &cellIncomingOverlay{call: ui.TelCall{ID: "c1", Number: "4008208820", Dir: "in", State: "incoming"}, at: time.Now()})
		}, true},
		{"the call", func(c *Core) {
			c.cells = map[string]ui.TelCall{"c2": {ID: "c2", Number: "13800000002", Name: "Li Si", Dir: "out", State: "active"}}
		}, true},
		{"Clock's alarm", func(c *Core) { c.overlays = append(c.overlays, alarm("com.phone.clock")) }, true},
		{"an app's call ringing", func(c *Core) {
			c.overlays = append(c.overlays, &incomingOverlay{app: chat, n: ui.Notification{ID: "v1", Title: "Wang Wu"}, at: time.Now()})
		}, false},
		{"an app's call", func(c *Core) {
			c.calls = map[string]*callInfo{"v1": {id: "v1", peer: "Wang Wu", app: chat, started: time.Now()}}
		}, false},
		{"another app's alarm", func(c *Core) { c.overlays = append(c.overlays, alarm("com.test.pills")) }, false},
	} {
		c := outerCore(t)
		tc.setup(c)
		if f := sent(c); f["title"] == nil || (f["wrap"] == true) != tc.wrap {
			t.Errorf("%s: sent %v, want wrap %v", tc.what, f, tc.wrap)
		}
	}
	c := outerCore(t)
	c.overlays = append(c.overlays, &alertOverlay{alert: ui.SMSAlert{ID: "cb1", Level: ui.AlertPresidential, Text: drillAlert}, at: time.Now()})
	if f := sent(c); f["mode"] != outerAlarm || f["head"] != nil || f["title"] != tr.T("National alert") || f["detail"] != drillAlert || f["wrap"] != true {
		t.Errorf("an emergency alert: sent %v", f)
	}
}

// The outer display counts the system's notice of an app's missed call
// (missedCall) among the missed calls, as the dialer's; before, it was
// one of the other notifications.
func TestOuterCountsAppsMissedCalls(t *testing.T) {
	c := textCore(t)
	chat := c.appByID("com.test.a")
	dialer := &App{M: &Manifest{ID: appDialer, Name: "Phone"}}
	c.notifs = []*notif{{app: dialer, n: ui.Notification{ID: "missed:13800000002", Title: "Missed call", Body: "Li Si"}}}
	c.missedCall(&incomingOverlay{app: chat, n: ui.Notification{ID: "v1", Kind: "call", Title: "Wang Wu"}})
	c.addNotif(chat, ui.Notification{ID: "m1", Title: "Wang Wu", Body: "See you"})
	want := []string{tr.T("Missed calls: %d", 2), tr.T("Notifications: %d", 1)}
	if got := c.outerLines(Power{Level: 82}); !slices.Equal(got, want) {
		t.Fatalf("the outer display's lines %q, want %q", got, want)
	}
}

// The outer display before the battery first answers: its frame says the
// level is not known (battery_unknown; battery, 0, left out as before)
// and the headless one writes "--%" where the level goes. The battery
// answering is a new frame, at 0% too. Before, it showed 0%.
func TestTheOuterDisplayBeforeTheBatteryAnswers(t *testing.T) {
	c := outerCore(t)
	c.powerOverride = nil
	set := battmgrStandIn(t)
	sent := func() (n int, frame map[string]any, top string) {
		t.Helper()
		top, _, _ = strings.Cut(outerPicture(t, c), "\n")
		raw, err := json.Marshal(c.outer.shown)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			t.Fatal(err)
		}
		return c.outer.n, frame, top
	}
	n, f, top := sent()
	if f["battery_unknown"] != true || f["battery"] != nil || !strings.HasSuffix(top, " --%|") {
		t.Errorf("before the battery answers: %v, status row %q", f, top)
	}
	set(halpower.Supply{Level: 0})
	if m, f, top := sent(); m != n+1 || f["battery_unknown"] != nil || !strings.HasSuffix(top, " 0%|") {
		t.Errorf("the battery answering at 0%%: frame %d after %d, %v, status row %q", m, n, f, top)
	}
	set(halpower.Supply{Level: 64})
	if _, f, top := sent(); f["battery"] != 64.0 || !strings.HasSuffix(top, " 64%|") {
		t.Errorf("at 64%%: %v, status row %q", f, top)
	}
}

// The outer display's frames name the language in force as the inner
// display's do (lang; zh-Hant-HK for Traditional Chinese in Hong Kong),
// the forms the renderer draws their Han characters in. The region
// turning to Hong Kong changes the forms, not the text: a frame of its
// own. A blank one names none. Before, none named it.
func TestOuterFramesNameTheLanguage(t *testing.T) {
	c := outerCore(t)
	c.settings.Region = "TW"
	sent := func() (n int, lang any) {
		t.Helper()
		var frame map[string]any
		raw, err := json.Marshal(c.outer.shown)
		if err == nil {
			err = json.Unmarshal(raw, &frame)
		}
		if err != nil {
			t.Fatal(err)
		}
		return c.outer.n, frame["lang"]
	}
	c.outerUpdate()
	if _, lang := sent(); lang != i18n.SimplifiedChinese {
		t.Errorf("in Simplified Chinese: lang %v", lang)
	}
	i18n.SetLang(i18n.TraditionalChinese)
	c.outerUpdate()
	n, lang := sent()
	if lang != i18n.TraditionalChinese {
		t.Errorf("in Traditional Chinese: lang %v", lang)
	}
	c.settings.Region = "HK"
	c.outerUpdate()
	if m, lang := sent(); m != n+1 || lang != "zh-Hant-HK" {
		t.Errorf("in Hong Kong: frame %d after %d, lang %v, want zh-Hant-HK", m, n, lang)
	}
	c.lid.shut = false
	c.outerUpdate()
	if _, lang := sent(); lang != nil {
		t.Errorf("the lid open: lang %v, want none", lang)
	}
}

// The Shell sends the renderer's outer display a frame when what it shows
// changes: whole the first time, when the mode changes, at the power key
// and once an hour, otherwise only what changed. The renderer's answer
// that it drew the last frame ends the wait a suspend makes; one that it
// could not is logged once, and so is the panel drawing again. A renderer
// without the feature is sent nothing, so that nothing waits for it; the
// next renderer gets the picture whole.
func TestOuterSends(t *testing.T) {
	c := outerCore(t)
	log := screenLogTo(t)
	p := &outerPanel{c: c}
	c.gui = outerGUI(c, p, "outer")
	c.outerRenderer()
	c.outerUpdate()
	c.outerTick()
	got := p.frames()
	if len(got) != 1 || got[0].N != 1 || !got[0].Full || got[0].Mode != outerIdle || got[0].Time != "09:41" || got[0].Net != "CMCC" ||
		got[0].Signal != 3 || got[0].Battery != 82 {
		t.Fatalf("the first frames %+v, want one, whole, of the time", got)
	}
	if c.outer.drawn == nil {
		t.Fatal("nothing waits for the renderer to draw it")
	}
	reported(t, c, `{"t":"outer","n":1}`)
	if c.outer.drawn != nil {
		t.Fatal("drawn, the frame is still waited for")
	}
	step := func(what string, f func(), want func(OuterFrame) bool) {
		t.Helper()
		n := len(p.frames())
		f()
		got := p.frames()
		if len(got) != n+1 || got[n].N != c.outer.n || !want(got[n]) {
			t.Fatalf("%s: sent %+v", what, got[n:])
		}
	}
	step("the battery down", func() {
		c.powerOverride = &Power{Level: 81}
		c.outerUpdate()
	}, func(f OuterFrame) bool { return !f.Full && f.Battery == 81 })
	step("a minute later", func() {
		moveTo(c, c.now().Add(time.Minute))
		c.outerTick()
	}, func(f OuterFrame) bool { return !f.Full && f.Time == "09:42" })
	step("the lid open", func() {
		c.lid.shut = false
		c.outerUpdate()
	}, func(f OuterFrame) bool { return f.Full && f.same(OuterFrame{Mode: outerOff}) })
	step("the lid shut", func() {
		c.lid.shut = true
		c.outerUpdate()
	}, func(f OuterFrame) bool { return f.Full && f.Mode == outerIdle })
	n := len(p.frames())
	c.outerUpdate()
	c.outerTick()
	if got := p.frames(); len(got) != n {
		t.Fatalf("nothing changed: sent %+v", got[n:])
	}
	before := *c.outer.shown
	step("the power key", c.outerRefresh, func(f OuterFrame) bool { return f.Full && f.same(before) && f.Time == "09:42" })
	step("an hour later", func() {
		moveTo(c, c.now().Add(time.Hour))
		c.outerTick()
	}, func(f OuterFrame) bool { return f.Full && f.Time == "10:42" })
	if last := c.outer.n; last != 7 {
		t.Fatalf("%d frames sent, want 7", last)
	}
	reported(t, c, `{"t":"outer","n":6}`)
	if c.outer.drawn == nil {
		t.Fatal("frame 6 drawn: frame 7 is no longer waited for")
	}
	reported(t, c, `{"t":"outer","n":7,"err":"spi: timed out"}`)
	if c.outer.drawn != nil {
		t.Fatal("the renderer answered frame 7: it is still waited for")
	}
	step("the battery down again", func() {
		c.powerOverride = &Power{Level: 80}
		c.outerUpdate()
	}, func(f OuterFrame) bool { return !f.Full && f.Battery == 80 })
	reported(t, c, `{"t":"outer","n":8,"err":"spi: timed out"}`)
	reported(t, c, `{"t":"outer","n":8}`)
	if s := log.String(); strings.Count(s, "outer display: frame 7 not drawn: spi: timed out\n") != 1 || strings.Contains(s, "frame 8 not drawn") ||
		strings.Count(s, "outer display: drawn again (frame 8)\n") != 1 {
		t.Errorf("the log:\n%s", s)
	}
	c.gui.info.Features = nil
	n = len(p.frames())
	c.powerOverride = &Power{Level: 79}
	c.outerUpdate()
	if got := p.frames(); len(got) != n || c.outer.drawn != nil || c.outer.shown.Battery != 79 {
		t.Fatalf("a renderer that does not draw the outer display: sent %+v, waiting %v, shown %+v", got[n:], c.outer.drawn != nil, c.outer.shown)
	}
	c.gui.info.Features = []string{"outer"}
	step("a new renderer", c.outerRenderer, func(f OuterFrame) bool { return f.Full && f.Battery == 79 })
}

// shell/testdata/sku-flip.json, for phone-shell --sku on the developer
// machine, is the first flip's lid and outer display: the selftest's
// simulated one under the panel's own name.
func TestOuterTestSKU(t *testing.T) {
	s, err := SimulatedSKU(filepath.Join("testdata", "sku-flip.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := simOuter
	want.Display = "Sharp LS013B7DH05"
	if s.Lid != "Lid" || s.Outer != want {
		t.Errorf("the test SKU: lid %q, outer %+v", s.Lid, s.Outer)
	}
}

// Only a phone with an outer display that holds its picture has it drawn:
// a bar, a lid without an outer display, an LCD or an OLED outer display
// (not driven yet) send the renderer nothing, have no headless outer
// display and nothing for a suspend to wait for. The handshake names the
// outer display only where the SKU has one.
func TestOuterOnlyOnFlips(t *testing.T) {
	for name, sku := range map[string]SKU{
		"bar":                {ID: "test"},
		"lid only":           flipSKU("", "Lid"),
		"OLED outer display": flipSKU("oled", "Lid"),
		"LCD outer display":  flipSKU("lcd", ""),
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := nightCore(t, sku)
			c.lid.shut = true
			p := &outerPanel{c: c, answers: true}
			c.gui = outerGUI(c, p, "outer", "lid")
			c.outerRenderer()
			c.outerTick()
			c.outerRefresh()
			c.notified()
			if got := p.frames(); len(got) != 0 || c.outer.shown != nil || c.outer.drawn != nil || c.outer.n != 0 || c.RenderOuter() != nil {
				t.Errorf("sent %+v, shown %+v, waiting %v, headless %v", got, c.outer.shown, c.outer.drawn != nil, c.RenderOuter() != nil)
			}
			if msg := c.powerShut(); strings.Contains(msg, "outer display") {
				t.Errorf("the power key under the lid: %q", msg)
			}
			sku.Device = "bar-t9"
			d, _ := sku.SKUDevice()
			raw, _ := json.Marshal(d)
			if has := strings.Contains(string(raw), `"outer"`); has != (sku.Outer.Kind != "") {
				t.Errorf("the handshake's device %s", raw)
			}
		})
	}
	d, _ := SKU{Device: "bar-t9", Lid: "Lid", Outer: simOuter}.SKUDevice()
	raw, _ := json.Marshal(d)
	var got struct {
		Outer SKUOuter `json:"outer"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Outer != simOuter {
		t.Errorf("a flip's handshake %s: %v", raw, err)
	}
}

// The handshake gives the renderer the outer display, which it finds by
// its DRM driver's name; a renderer that draws it (feature "outer") gets
// the picture whole as it starts and answers each frame it drew.
func TestOuterHandshake(t *testing.T) {
	c := loopCore(t, t.TempDir())
	dir := t.TempDir()
	hello, frames, renderer := filepath.Join(dir, "hello.json"), filepath.Join(dir, "frames"), filepath.Join(dir, "renderer")
	script := strings.NewReplacer("HELLO", hello, "FRAMES", frames).Replace(`#!/bin/sh
read -r hello
echo "$hello" > HELLO
echo '{"t":"ready","proto":"phone.frame/1","renderer":{"name":"x"},"features":["outer","lid"]}'
while read -r line; do
	case "$line" in
	'{"t":"outer",'*)
		echo "$line" >> FRAMES
		n=${line#*'"n":'}
		echo "{\"t\":\"outer\",\"n\":${n%%[!0-9]*}}"
		;;
	esac
done
`)
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sku := SKU{Device: "bar-t9", Lid: "Lid", Outer: simOuter}
	dev, _ := sku.SKUDevice()
	err := c.onLoop(func() error {
		c.cfg.SKU.Lid, c.cfg.SKU.Outer = sku.Lid, sku.Outer
		c.lid.shut = true
		_, err := StartGUI(c, renderer, dev)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui.Close(); return nil }) })
	until(t, c, "the first frame drawn", func() bool { return c.outer.n >= 1 && c.outer.drawn == nil })
	_ = c.onLoop(func() error {
		c.powerOverride = &Power{Level: 55}
		c.outerUpdate()
		return nil
	})
	until(t, c, "the frame of the battery at 55% drawn", func() bool { return c.outer.shown.Battery == 55 && c.outer.drawn == nil })
	raw, _ := os.ReadFile(frames)
	var sent []OuterFrame
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var m outerMsg
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("frame %q: %v", l, err)
		}
		sent = append(sent, m.OuterFrame)
	}
	if len(sent) < 2 || !sent[0].Full || sent[0].N != 1 || sent[0].Mode != outerIdle || sent[len(sent)-1].Battery != 55 || sent[len(sent)-1].Full {
		t.Errorf("the renderer got %+v", sent)
	}
	var h struct {
		Device struct {
			Outer *SKUOuter `json:"outer"`
		} `json:"device"`
	}
	raw, _ = os.ReadFile(hello)
	if err := json.Unmarshal(raw, &h); err != nil || h.Device.Outer == nil || *h.Device.Outer != simOuter {
		t.Errorf("hello %s: %v", raw, err)
	}
}

// readPBM reads the outer display's snapshot, a binary PBM (P4) at the
// panel's size: its raw bytes and whether each row's pixels are black.
func readPBM(t *testing.T, file string) ([]byte, [][]bool) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	w, h := simOuter.Width, simOuter.Height
	head, stride := fmt.Sprintf("P4\n%d %d\n", w, h), (w+7)/8
	if !strings.HasPrefix(string(raw), head) || len(raw) != len(head)+stride*h {
		t.Fatalf("%s: not a %dx%d PBM: %q", file, w, h, raw[:min(len(raw), 16)])
	}
	rows := make([][]bool, h)
	for y := range rows {
		rows[y] = make([]bool, w)
		for x := range rows[y] {
			rows[y][x] = raw[len(head)+y*stride+x/8]&(0x80>>(x%8)) != 0
		}
	}
	return raw, rows
}

// inked counts the black pixels in rows y0 to y1 (not included).
func inked(rows [][]bool, y0, y1 int) int {
	n := 0
	for _, r := range rows[y0:y1] {
		for _, b := range r {
			if b {
				n++
			}
		}
	}
	return n
}

// phone-paint draws the outer display: it says so in "ready", answers each
// frame as drawn, and a snapshot writes what the panel holds as
// <name>.outer.pbm, 1-bit at the panel's 144 x 168: with the lid shut the
// status row and the time, a battery level of its own, all white with the
// lid open. The same frame drawn whole again is the same picture, and a
// phone-paint started after it is sent the picture whole and draws the
// same, in each language and in Hong Kong's forms. In Traditional Chinese
// a frame drawn before any of the inner display's (a renderer's first; on
// a panel, any while the inner display is dark) had its Han characters in
// Simplified forms: the "outer" message named no language. Before,
// phone-paint drew no outer display: it was sent no frame and wrote no
// picture of it.
func TestOuterOnPhonePaint(t *testing.T) {
	paint := prebuilt.Paint(t)
	type place struct{ name, lang, region string }
	var places []place
	for _, l := range i18n.Languages() {
		places = append(places, place{l.ID, l.ID, ""})
	}
	places = append(places, place{"zh-Hant-HK", i18n.TraditionalChinese, "HK"})
	for _, p := range places {
		t.Run(p.name, func(t *testing.T) {
			t.Setenv("PHONE_LANG", p.lang)
			outerOnPhonePaint(t, paint, p.region)
		})
	}
}

func outerOnPhonePaint(t *testing.T, paint, region string) {
	c := loopCore(t, t.TempDir())
	snaps := t.TempDir()
	sku := SKU{Device: "bar-t9", Lid: "Lid", Outer: simOuter}
	dev, _ := sku.SKUDevice()
	start := func() {
		t.Helper()
		err := c.onLoop(func() error {
			if c.gui != nil {
				c.gui.Close()
			}
			_, err := StartGUI(c, paint, dev, "--headless", "--snap-dir", snaps)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	_ = c.onLoop(func() error {
		c.cfg.SKU.Lid, c.cfg.SKU.Outer = sku.Lid, sku.Outer
		c.settings.Region = region
		c.powerOverride = &Power{Level: 82}
		moveTo(c, time.Date(2026, 12, 15, 9, 41, 5, 0, c.zone()))
		return nil
	})
	// Headless, phone-paint reports no lid, so each one starts with it open
	// (lidReader): it is shut here as a lid's report would.
	shutLid := func() {
		c.lid.shut = true
		c.outerUpdate()
	}
	start()
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui.Close(); return nil }) })
	var features []string
	_ = c.onLoop(func() error { features = c.gui.info.Features; return nil })
	if !slices.Contains(features, "outer") {
		t.Fatalf("phone-paint's features %v: no outer", features)
	}
	// snap waits for the last frame sent to be drawn without an error, then
	// has the renderer write the outer display as it holds it.
	snap := func(name string, change func()) ([]byte, [][]bool) {
		t.Helper()
		_ = c.onLoop(func() error { change(); return nil })
		until(t, c, name+" drawn", func() bool { return c.outer.n >= 1 && c.outer.drawn == nil })
		err := c.onLoop(func() error {
			if c.outer.err != "" {
				return fmt.Errorf("frame %d not drawn: %s", c.outer.n, c.outer.err)
			}
			c.Render()
			return c.gui.Snap(name)
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return readPBM(t, filepath.Join(snaps, name+".outer.pbm"))
	}
	shut, rows := snap("shut", shutLid)
	if inked(rows, 0, 15) == 0 || inked(rows, 20, 60) == 0 {
		t.Errorf("the lid shut: status row %d and time %d black pixels, want both", inked(rows, 0, 15), inked(rows, 20, 60))
	}
	if again, _ := snap("refreshed", c.outerRefresh); !bytes.Equal(again, shut) {
		t.Error("the same frame drawn whole again: not the same picture")
	}
	low, _ := snap("low", func() {
		c.powerOverride = &Power{Level: 15}
		c.outerUpdate()
	})
	if bytes.Equal(low, shut) {
		t.Error("the battery at 15%: the same picture as at 82%")
	}
	if _, rows := snap("open", func() {
		c.lid.shut = false
		c.outerUpdate()
	}); inked(rows, 0, len(rows)) != 0 {
		t.Errorf("the lid open: %d black pixels, want none", inked(rows, 0, len(rows)))
	}
	if again, _ := snap("shut-again", shutLid); !bytes.Equal(again, low) {
		t.Error("the lid shut again: not the picture before it opened")
	}
	start()
	if restarted, _ := snap("restarted", shutLid); !bytes.Equal(restarted, low) {
		t.Error("the next phone-paint: not the picture the one before showed")
	}
}

// A suspend waits until the renderer drew the outer display's last frame,
// so that the panel holds what the phone asleep shows; a renderer that
// does not answer holds it up no longer than outerDrawWait, and one that
// does not draw the outer display not at all.
func TestSleepWaitsForTheOuterFrame(t *testing.T) {
	for _, tc := range []struct {
		name     string
		features []string
		answers  bool
		waits    bool
	}{
		{"drawn", []string{"outer"}, true, false},
		{"never drawn", []string{"outer"}, false, true},
		{"a renderer that does not draw it", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := nightCore(t, flipSKU("memory-lcd", "Lid"))
			log := screenLogTo(t)
			p := &outerPanel{c: c, answers: tc.answers}
			c.gui = outerGUI(c, p, tc.features...)
			c.lidSwitched(true)
			c.clockSkew += awakeAfterWake
			var asked time.Time
			s.by = func(wake time.Time) string {
				if asked.IsZero() {
					asked = time.Now()
				}
				moveTo(c, wake)
				return "irq 90"
			}
			start := time.Now()
			sleepNight(t, c)
			took, waited := asked.Sub(start), strings.Contains(log.String(), "not drawn after")
			switch {
			case asked.IsZero():
				t.Fatal("the phone did not suspend")
			case tc.waits && (took < outerDrawWait-50*time.Millisecond || !waited):
				t.Errorf("suspended %s after it began, logged %v: want it to wait %s and say so", took, waited, outerDrawWait)
			case !tc.waits && (took >= outerDrawWait/2 || waited):
				t.Errorf("suspended %s after it began, logged %v: want no wait", took, waited)
			}
			if sent := len(p.frames()); (sent > 0) != (tc.features != nil) {
				t.Errorf("%d frames sent", sent)
			}
		})
	}
}
