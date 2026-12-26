package shell

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kario-os/kario/audio"
	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// A flip's outer display (the SKU's outer, 24-sku-framework.md §9.10.14).
// The Shell says what it shows (OuterFrame, the "outer" message of
// 23-renderer-protocol.md); the renderer, which owns both displays, lays
// it out and draws it, and says when the panel holds it. One that holds
// its picture with the phone asleep (a memory LCD, e-paper) shows, with
// the lid shut, the time and the status, a call ringing, the call going
// on or an alarm ringing; with the lid open it is blank. A wake each
// minute redraws the time (sleep.go), and a suspend waits until the
// renderer drew the last frame (outerWait). An LCD or an OLED outer
// display, which shows nothing unlit, is not driven yet.
type outerState struct {
	// sim: the selftest gave the phone simOuter (sku-outer on).
	sim bool
	// clock: the time the outer display is to show.
	clock string
	// shown: the last frame, nil before the first to this renderer; n
	// numbers the frames; full: when the last one drawn whole went.
	shown *OuterFrame
	n     int
	full  time.Time
	// drawn is closed once the renderer drew frame n or could not, nil
	// while no frame waits; err: the last frame it could not draw.
	drawn chan struct{}
	err   string
}

// OuterFrame is what the outer display shows: the "outer" message
// (23-renderer-protocol.md), laid out and drawn by the renderer as a frame
// is. The renderer answers {"t":"outer","n":N} once the panel holds frame
// N, with "err" when it could not draw it.
type OuterFrame struct {
	N int `json:"n"`
	// Mode: outerIdle, outerRing, outerCall, outerAlarm or outerOff.
	Mode string `json:"mode"`
	// Full: draw the whole panel anew, not only what changed: the first
	// frame to a renderer, the power key under the lid, once an hour
	// (e-paper clears its ghosts then).
	Full bool `json:"full,omitempty"`
	// Lang: the language in force as frames name it (frameLang), the
	// forms the renderer draws the Han characters in. A renderer gets the
	// outer display's first frame before any of the inner display's, and
	// on a panel draws none of those while the inner display is dark.
	Lang string `json:"lang,omitempty"`
	// Time and Date: the clock, as the status bar's and the standby
	// screen's.
	Time string `json:"time,omitempty"`
	Date string `json:"date,omitempty"`
	// The status: the operator, as the standby screen names it, or why
	// there is none (as the status bar says it: FrameStatus), its bars
	// (0-4), the battery in percent, charging.
	Net      string `json:"net,omitempty"`
	Signal   int    `json:"signal,omitempty"`
	Battery  int    `json:"battery,omitempty"`
	Charging bool   `json:"charging,omitempty"`
	// BatteryUnknown: the battery has not answered yet (FrameStatus'):
	// Battery says nothing.
	BatteryUnknown bool `json:"battery_unknown,omitempty"`
	// Head says what goes on (a call ringing, the call's time, the alarm);
	// Title is who calls, the alarm's time or the alert's level, Detail
	// their number, the alarm's label or the alert's text. Idle has none of
	// them.
	Head   string `json:"head,omitempty"`
	Title  string `json:"title,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Wrap: Title and Detail are the system's own text (who calls as
	// Contacts names them or their number, the label the user gave an
	// alarm in Clock, an alert), which the renderer may wrap to show it
	// whole. Without it either may be an app's (an app's call: who calls
	// as the app names them and the app's name; another app's alarm's
	// label), which stays on one line: wrapped, its next line would stand
	// where the system's next line does.
	Wrap bool `json:"wrap,omitempty"`
	// Lines: short lines under the rest, the most important first: the
	// missed calls, messages and other notifications counted (never what
	// they say: anyone sees the outer display), charging, the next alarm,
	// what plays; with a call ringing, what the lid and the power key do.
	Lines []string `json:"lines,omitempty"`
}

// The outer display's modes: the time and the status (idle), a call
// ringing, the call going on, an alarm ringing or an emergency alert, blank
// (the lid open).
const (
	outerIdle  = "idle"
	outerRing  = "ring"
	outerCall  = "call"
	outerAlarm = "alarm"
	outerOff   = "off"
)

// outerDrawWait is how long a suspend waits for the renderer to draw the
// outer display's last frame (a memory LCD takes some 30 ms).
const outerDrawWait = 500 * time.Millisecond

// holdsPicture: the panel keeps its picture with the phone asleep (a
// memory LCD at microwatts, e-paper unpowered); an LCD or an OLED shows
// nothing unlit.
func (o SKUOuter) holdsPicture() bool { return o.Kind == "memory-lcd" || o.Kind == "e-paper" }

// simOuter is the outer display the selftest gives a phone without one
// (sku-outer on): the first flip's (sku/displays/ls013b7dh05.toml).
var simOuter = SKUOuter{Display: "Sharp LS013B7DH05 (simulated)", Width: 144, Height: 168, WidthMM: 20.88, HeightMM: 24.36,
	Kind: "memory-lcd", Color: "mono", DRMDriver: "sharp_memory_display"}

// outerSKU is the phone's outer display: the SKU's, or simOuter.
func (c *Core) outerSKU() SKUOuter {
	if c.outer.sim {
		return simOuter
	}
	return c.cfg.SKU.Outer
}

// SetOuterSKU gives the phone the simulated outer display (selftest), or
// its own back (false); either starts drawn whole.
func (c *Core) SetOuterSKU(on bool) {
	c.outer.sim = on
	c.outerRenderer()
}

// outerTick keeps the outer display's time to the minute and what it shows
// up to date: the housekeeping and each wake run it.
func (c *Core) outerTick() {
	if !c.outerSKU().holdsPicture() {
		return
	}
	c.outer.clock = c.clockText(c.now())
	c.outerUpdate()
}

// outerShows: the outer display holds a picture asleep and no open lid
// blanks it.
func (c *Core) outerShows() bool {
	return c.outerSKU().holdsPicture() && (c.cfg.SKU.Lid == "" || c.lid.shut)
}

// outerMinute is the wake for the outer display's next minute, rtcEarly
// into it so that the RTC does not ring before it; zero where the outer
// display does not show the time asleep, and with the lid open: closing it
// wakes the phone, which then draws the time.
func (c *Core) outerMinute(now time.Time) time.Time {
	if !c.outerShows() {
		return time.Time{}
	}
	return now.Truncate(time.Minute).Add(time.Minute + rtcEarly)
}

// outerUpdate sends the outer display what it is to show when that
// changed. What changes it at once (the lid, a call, an alarm, a
// notification) calls it; the housekeeping catches the rest.
func (c *Core) outerUpdate() { c.outerSend(false) }

// outerRefresh has the outer display drawn whole, changed or not: the
// power key under the lid.
func (c *Core) outerRefresh() { c.outerSend(true) }

func (c *Core) outerSend(full bool) {
	if !c.outerSKU().holdsPicture() {
		return
	}
	o := &c.outer
	f := c.outerFrame().oneLine()
	if o.shown != nil && !full && f.same(*o.shown) {
		return
	}
	now := c.now()
	f.Full = full || o.shown == nil || f.Mode != o.shown.Mode || ago(now, o.full) >= time.Hour
	if o.shown == nil || f.Mode != o.shown.Mode {
		c.screenLog("outer display: %s", f.Mode)
	}
	o.n++
	f.N = o.n
	if f.Full {
		o.full = now
	}
	o.shown = &f
	if g := c.gui; g != nil && g.info.Has("outer") {
		if o.drawn == nil {
			o.drawn = make(chan struct{})
		}
		g.Outer(f)
	}
}

// outerDrawn: the renderer drew frame n on the outer display, or could not
// (err, logged when it changes).
func (c *Core) outerDrawn(n int, err string) {
	o := &c.outer
	if err != o.err {
		if err != "" {
			c.screenLog("outer display: frame %d not drawn: %s", n, err)
		} else {
			c.screenLog("outer display: drawn again (frame %d)", n)
		}
		o.err = err
	}
	if n >= o.n && o.drawn != nil {
		close(o.drawn)
		o.drawn = nil
	}
}

// outerRenderer: a renderer started. The one before drew nothing more;
// this one gets the picture whole.
func (c *Core) outerRenderer() {
	o := &c.outer
	if o.drawn != nil {
		close(o.drawn)
		o.drawn = nil
	}
	o.shown, o.err = nil, ""
	c.outerUpdate()
}

// outerWait waits, off the loop, until the renderer drew the outer
// display's last frame (drawn, which the loop took after outerTick; nil
// when none waits), no longer than outerDrawWait: then the panel holds
// what a suspend leaves it showing. False when it waited in vain.
func outerWait(drawn <-chan struct{}) bool {
	if drawn == nil {
		return true
	}
	t := time.NewTimer(outerDrawWait)
	defer t.Stop()
	select {
	case <-drawn:
		return true
	case <-t.C:
		return false
	}
}

// outerFrame is what the outer display is to show now.
func (c *Core) outerFrame() OuterFrame {
	if c.cfg.SKU.Lid != "" && !c.lid.shut {
		return OuterFrame{Mode: outerOff}
	}
	now := c.now()
	pw := c.shownPower()
	f := OuterFrame{Mode: outerIdle, Lang: c.frameLang(), Time: c.clockText(now), Date: dateText(now), Net: tr.T("No service"),
		Battery: pw.Level, Charging: pw.Charging, BatteryUnknown: pw.Unknown}
	switch net := c.simNet(); {
	case c.settings.Airplane:
		f.Net = airplaneMark
	case net != "":
		f.Net = net
	case c.tel != nil && c.tel.Registered:
		f.Net, f.Signal = firstNonEmpty(c.tel.Operator, c.netLabel()), c.shownSignal()
	}
	for i := len(c.overlays) - 1; i >= 0; i-- {
		switch o := c.overlays[i].(type) {
		case *cellIncomingOverlay:
			f.Mode, f.Head, f.Title, f.Wrap = outerRing, tr.T("Incoming call"), callerName(o.call), true
			if o.call.Name != "" {
				f.Detail = o.call.Number
			}
			f.Lines = c.outerRingLines(o, o.ringNote(c))
			return f
		case *incomingOverlay:
			f.Mode, f.Head, f.Title, f.Detail = outerRing, firstNonEmpty(o.n.Body, tr.T("Video call invitation")), o.n.Title, o.app.M.Name
			f.Lines = c.outerRingLines(o, "")
			return f
		case *alarmOverlay:
			f.Mode, f.Head, f.Title, f.Detail = outerAlarm, tr.T("The alarm is ringing"), o.entry.Time, o.label()
			f.Wrap = o.entry.App == appClock
			if c.powerKey {
				f.Lines = []string{tr.T("Power key snoozes")}
			}
			return f
		case *alertOverlay:
			// No head: the level says it is an alert, and the text gets its row.
			f.Mode, f.Title, f.Detail, f.Wrap = outerAlarm, alertTitle(o.alert.Level), o.alert.Text, true
			return f
		case *sosOverlay:
			// The keypad under the lid counts for nothing: a volume key
			// cancels there (sosSideKey).
			f.Mode, f.Head, f.Title, f.Detail, f.Wrap = outerAlarm, tr.T("SOS"), tr.T("Calling in %d s", o.left()), c.sosCalls(), true
			f.Lines = []string{tr.T("A volume key cancels")}
			return f
		}
	}
	if call, _ := c.shownCell(); call != nil {
		f.Mode, f.Head, f.Title, f.Wrap = outerCall, c.cellStatus(), callerName(*call), true
		if call.Name != "" {
			f.Detail = call.Number
		}
		return f
	}
	if ci := c.liveVoIP(); ci != nil {
		f.Mode, f.Head, f.Title, f.Detail = outerCall, tr.T("● Call %s", clock(time.Since(ci.started))), ci.peer, ci.app.M.Name
		return f
	}
	f.Lines = c.outerLines(pw)
	return f
}

// callerName is who calls, as the incoming-call screen names them.
func callerName(call ui.TelCall) string {
	return firstNonEmpty(call.Name, call.Number, tr.T("Unknown number"))
}

// outerRingLines are a ringing call's lines: why it does not ring aloud,
// what opening the lid and the power key do.
func (c *Core) outerRingLines(o overlay, note string) []string {
	var lines []string
	if note != "" {
		lines = append(lines, note)
	}
	if c.lidAnswers() && !c.lidHushed(o) {
		lines = append(lines, tr.T("Open the lid to answer"))
	}
	if c.powerKey && c.ringing() {
		lines = append(lines, tr.T("Power key silences"))
	}
	return lines
}

// outerLines are the idle outer display's lines: the notifications
// counted, charging, the next alarm, what plays.
func (c *Core) outerLines(pw Power) []string {
	var lines []string
	missed, messages, other := 0, 0, 0
	for _, n := range c.notifs {
		switch _, voip := c.missedCallApp(n); {
		case n.ongoing:
		case voip, n.app.M.ID == appDialer && strings.HasPrefix(n.n.ID, "missed:"):
			missed++
		case c.defaultSMSApp(n.app):
			messages++
		default:
			other++
		}
	}
	if missed > 0 {
		lines = append(lines, tr.T("Missed calls: %d", missed))
	}
	if messages > 0 {
		lines = append(lines, tr.T("Messages: %d", messages))
	}
	if other > 0 {
		lines = append(lines, tr.T("Notifications: %d", other))
	}
	switch {
	case pw.Charging && pw.Level >= 100:
		lines = append(lines, tr.T("Fully charged"))
	case pw.Charging && pw.Fast:
		lines = append(lines, tr.T("Fast charging"))
	case pw.Charging:
		lines = append(lines, tr.T("Charging"))
	}
	if l := c.nextAlarmLine(); l != "" {
		lines = append(lines, l)
	}
	if l := c.playingLine(); l != "" {
		lines = append(lines, l)
	}
	return lines
}

// nextAlarmLine names the next alarm, as the standby screen does; "" with
// none on.
func (c *Core) nextAlarmLine() string {
	var next *alarmEntry
	if c.alarms != nil {
		for _, e := range c.alarms.list {
			if e.On && !e.Next.IsZero() && (next == nil || e.Next.Before(next.Next)) {
				next = e
			}
		}
	}
	if next == nil {
		return ""
	}
	line := tr.T("Alarm %s", next.Time)
	if next.Snoozed {
		line = tr.T("Alarm %s (snoozed)", next.Next.In(c.zone()).Format("15:04"))
	}
	if next.Label != "" {
		line += " " + next.Label
	}
	return line
}

// playingLine names what plays, as the standby screen does; "" when
// nothing does.
func (c *Core) playingLine() string {
	for _, st := range c.streams {
		if st.Category == audio.Media && st.State == ui.PlayPlaying {
			return tr.T("Playing %s", c.mediaTitle(st))
		}
	}
	return ""
}

// oneLine is f with each text that stays on one row made one line
// (i18n.ToOneLine): an app's (who calls in its call, its notification's
// text, what plays) may hold line breaks and tabs. An alarm's or alert's
// text the system wraps (outerParagraph) keeps its line breaks.
func (f OuterFrame) oneLine() OuterFrame {
	for _, p := range []*string{&f.Net, &f.Head, &f.Title} {
		*p = i18n.ToOneLine(*p)
	}
	if !f.Wrap || f.Mode != outerAlarm {
		f.Detail = i18n.ToOneLine(f.Detail)
	}
	if len(f.Lines) > 0 {
		lines := make([]string, len(f.Lines))
		for i, l := range f.Lines {
			lines[i] = i18n.ToOneLine(l)
		}
		f.Lines = lines
	}
	return f
}

// same: f shows what g does (their numbers and Full aside).
func (f OuterFrame) same(g OuterFrame) bool {
	if len(f.Lines) != len(g.Lines) {
		return false
	}
	for i := range f.Lines {
		if f.Lines[i] != g.Lines[i] {
			return false
		}
	}
	f.N, g.N, f.Full, g.Full, f.Lines, g.Lines = 0, 0, false, false, nil, nil
	return f.Mode == g.Mode && f.Lang == g.Lang && f.Time == g.Time && f.Date == g.Date && f.Net == g.Net && f.Signal == g.Signal &&
		f.Battery == g.Battery && f.Charging == g.Charging && f.BatteryUnknown == g.BatteryUnknown && f.Head == g.Head && f.Title == g.Title && f.Detail == g.Detail &&
		f.Wrap == g.Wrap
}

// The text UI draws the outer display in cells of 8 x 16 pixels: the
// LS013B7DH05's 144 x 168 is 18 x 10 of them.
const outerCellW, outerCellH = 8, 16

// RenderOuter is the outer display as it shows now (the last frame sent),
// on a canvas of its size in the text UI's cells: the headless outer
// display, for the selftest and the tests; the pixel renderer draws its
// own. Nil without a picture-holding outer display.
func (c *Core) RenderOuter() *cv.Canvas {
	o := c.outerSKU()
	if !o.holdsPicture() {
		return nil
	}
	can := cv.New(max(o.Width/outerCellW, 1), max(o.Height/outerCellH, 1), cv.Style{})
	if f := c.outer.shown; f != nil {
		drawOuter(can, *f)
	}
	return can
}

// outerCallerLines is the most rows who calls takes, as on phone-paint's
// outer display (outer.rs's CALLER_LINES).
const outerCallerLines = 2

// outerGlued stands for a space inside a number while a line is broken:
// canvas.Breaks does not break beside it, as inside a word.
// outerNumberMarks is what a number is written with besides its digits
// ("+86 (10) 6552-9988,,1234#"), outerGlued among them. outer.rs's GLUED
// and NUMBER_MARKS.
const (
	outerGlued       = '\u00a0'
	outerNumberMarks = "+-()#*,.;/\u00a0"
)

// inNumber: a and b are both of a number, one of them a digit.
func inNumber(a, b rune) bool {
	digit := func(r rune) bool { return '0' <= r && r <= '9' }
	part := func(r rune) bool { return digit(r) || strings.ContainsRune(outerNumberMarks, r) }
	return part(a) && part(b) && (digit(a) || digit(b))
}

// outerNumber: s is a number and nothing else.
func outerNumber(s string) bool {
	return strings.ContainsAny(s, "0123456789") && strings.Trim(s, " 0123456789"+outerNumberMarks) == ""
}

// outerWrap is s in rows of w cells, broken where the text UI breaks its
// lines (canvas.Wrap) but not at a space inside a number; split: a row is
// broken inside a number all the same (one longer than a row).
func outerWrap(s string, w int) (rows []string, split bool) {
	r, glued := []rune(s), []rune(s)
	for i := 1; i+1 < len(r); i++ {
		if r[i] == ' ' && inNumber(r[i-1], r[i+1]) {
			glued[i] = outerGlued
		}
	}
	rows = cv.Wrap(string(glued), w)
	for i := range rows {
		if i+1 < len(rows) {
			a, _ := utf8.DecodeLastRuneInString(rows[i])
			b, _ := utf8.DecodeRuneInString(rows[i+1])
			split = split || inNumber(a, b)
		}
		rows[i] = strings.ReplaceAll(rows[i], string(outerGlued), " ")
	}
	return rows, split
}

// outerQuote is s on one row of w cells: where it is longer, cut in its
// middle with its end kept, as the text UI cuts an app's text it quotes
// (quoteLines, all of s quoted).
func outerQuote(s string, w int) string {
	return quoteLines(s, FrameQuote{Spans: [][2]int{{0, utf8.RuneCountInString(s)}}}, w)[0]
}

// outerCaller is who calls as the system names them (wrap) in at most
// outerCallerLines rows of w cells: a number, and a name that would break
// inside one, on one row (outerQuote); a longer name keeps its first rows
// and its end, its middle cut.
func outerCaller(s string, w int) []string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	rows, split := outerWrap(s, w)
	if len(rows) <= 1 || split || outerNumber(s) || rows[0] == "" {
		return []string{outerQuote(s, w)}
	}
	if len(rows) <= outerCallerLines {
		return rows
	}
	rest := s
	for _, l := range rows[:outerCallerLines-1] {
		r := []rune(rest)
		rest = strings.TrimLeft(string(r[min(utf8.RuneCountInString(l), len(r)):]), " ")
	}
	return append(rows[:outerCallerLines-1], outerQuote(rest, w))
}

// outerParagraph is an alarm's or alert's text (wrap) in rows of w cells,
// at most rows of them, the last ending in "…" where there is more.
func outerParagraph(s string, w, rows int) []string {
	lines, _ := outerWrap(s, w)
	if len(lines) > rows {
		lines = lines[:max(rows, 1)]
		last := strings.TrimSuffix(cv.Truncate(lines[len(lines)-1]+"…", w), "…")
		lines[len(lines)-1] = strings.TrimRight(last, " ") + "…"
	}
	return lines
}

// drawOuter lays a frame out on the canvas as phone-paint's outer.rs does,
// in cells: the status in the first row (the network at the left, the
// battery at the right); idle, the time and the date, the lines under them;
// otherwise the head, the title, the detail and, after a blank row, the
// lines, each centred on as many rows as it takes (none when empty). The
// system's own title (wrap) takes up to outerCallerLines rows
// (outerCaller), an alarm's or alert's detail every row above the lines
// (outerParagraph); without wrap, either may be an app's and stays on one
// row, cut in its middle (outerQuote). The head and the lines end in "…"
// where they are longer than a row. Off leaves it blank.
func drawOuter(can *cv.Canvas, f OuterFrame) {
	if f.Mode == outerOff {
		return
	}
	W, sty := can.W, cv.Style{}
	center := func(y int, s string) {
		s = cv.Truncate(s, W)
		can.Text((W-cv.StringWidth(s))/2, y, s, sty, W)
	}
	battery := levelText(f.Battery, f.BatteryUnknown)
	if f.Charging {
		battery = "⚡" + battery
	}
	bw := cv.StringWidth(battery)
	can.Text(W-bw, 0, battery, sty, bw)
	net := strings.TrimSpace(barsText(f.Signal) + " " + f.Net)
	can.Text(0, 0, cv.Truncate(net, W-bw-1), sty, W-bw-1)
	if f.Mode == outerIdle {
		center(2, f.Time)
		center(3, f.Date)
		for i, l := range f.Lines {
			if 5+i >= can.H {
				break
			}
			can.Text(0, 5+i, cv.Truncate(l, W), sty, W)
		}
		return
	}
	y := 2
	put := func(rows ...string) {
		for _, r := range rows {
			if y < can.H {
				center(y, r)
			}
			y++
		}
	}
	if f.Head != "" {
		put(f.Head)
	}
	switch {
	case f.Title == "":
	case f.Wrap:
		put(outerCaller(f.Title, W)...)
	default:
		put(outerQuote(f.Title, W))
	}
	switch {
	case f.Detail == "":
	case f.Wrap && f.Mode == outerAlarm:
		below := 0
		if len(f.Lines) > 0 {
			below = 1 + len(f.Lines)
		}
		put(outerParagraph(f.Detail, W, max(can.H-y-below, 1))...)
	default:
		put(outerQuote(f.Detail, W))
	}
	y++
	put(f.Lines...)
}
