package shell

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/audio/tts"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// The screen reader (Settings › Accessibility): it says what the focus is
// on, read from the node tree the renderers draw (the role, the text, the
// state, the place in the list: "Bluetooth, on, item 3 of 12"), and what
// changes: a new page or dialog, the focused item's state, a toast, a
// notification banner. In a text field it says what goes in, the
// candidate the input method highlights (or the letter a multi-tap key is
// on) and the mode # turns to: a mark by its name, a common character
// with a word holding it (readerwords.go); what the caret moves over, or
// what a selection takes in or lets go; what an edit deletes, not the
// text left. It says an emoji by its name, in whatever it says
// (spokenEmoji). The keys move the focus as always; the reader only
// speaks. Reading on demand, it says nothing by itself, and the
// accessibility shortcut held reads the focused item. The lines go to
// phone-audiod's speech service (audio/tts), whose engine is simulated.

type readerState struct {
	// What was read last: the page or dialog and its title, the focused
	// node and what was said of it, the toast and the banner, the page's
	// live lines, the input method's mode and what it highlights.
	place, title  string
	focus         string
	item          spokenItem
	toast, banner string
	live          []string
	mode, ime     string
	// heading: the heading of the focused node's group (readerHeading).
	heading string
	// described: the characters said with their word in this composition.
	described []string
	// beneath: the page and edit box the symbol table (symbols) or a menu
	// is open over.
	beneath struct {
		place, focus string
		item         spokenItem
		symbols      bool
	}
	// spoken numbers the lines this Shell asked for; said holds the
	// latest (tests and the selftest's "spoken").
	spoken int
	said   []spokenLine
}

type spokenLine struct {
	n    int
	text string
}

// spokenItem is a focused thing as the reader says it; value is the text
// of an edit box that is not secret, caret and anchor its caret and the
// other end of its selection (runes), edited: an edit in it made value.
type spokenItem struct {
	label, role, state, place string
	edit, edited              bool
	value                     string
	caret, anchor             int
}

func (s spokenItem) String() string { return joinSpoken(s.label, s.role, s.state, s.place) }

// joinSpoken puts the non-empty parts of a line together with the
// language's pause (a comma, not a list's enumeration comma).
func joinSpoken(parts ...string) string {
	out := ""
	for _, p := range parts {
		switch p = strings.TrimSpace(p); {
		case p == "":
		case out == "":
			out = p
		default:
			out = tr.T("%s, %s", out, p)
		}
	}
	return out
}

// setReader turns the screen reader on or off, saying so.
func (c *Core) setReader(on bool) {
	if c.settings.A11y.Reader == on {
		return
	}
	c.settings.A11y.Reader = on
	c.whenKept(func() {
		c.a11y.reader = readerState{spoken: c.a11y.reader.spoken, said: c.a11y.reader.said}
		if on {
			// Its user hears nothing if speech is down: told anew.
			c.a11y.speechDown = false
			c.speak(tr.T("Screen reader on"), true)
			return
		}
		c.speak(tr.T("Screen reader off"), true)
	})
}

// setReaderOnDemand: back to reading as the focus moves, the reader says
// the focused item's state at once, as the page may already show the new
// value read while on demand (Settings shows it before the Shell has it).
func (c *Core) setReaderOnDemand(on bool) {
	a := &c.settings.A11y
	was := a.OnDemand
	a.OnDemand = on
	if !was || on || !a.Reader {
		return
	}
	c.whenKept(func() {
		if c.BootProgress() >= 0 {
			return
		}
		r := &c.a11y.reader
		place, title, focus, item := c.readerView()
		c.speak(joinSpoken(item.state, item.place), true)
		r.place, r.title, r.focus, r.item = place, title, focus, item
	})
}

// speak hands a line to the speech service, its emoji said by name:
// interrupt cuts what is being said, else it waits its turn.
func (c *Core) speak(text string, interrupt bool) {
	if text = spokenText(text); text == "" {
		return
	}
	r := &c.a11y.reader
	r.spoken++
	if r.said = append(r.said, spokenLine{r.spoken, text}); len(r.said) > 64 {
		r.said = r.said[len(r.said)-64:]
	}
	if interrupt {
		c.aloudCut()
	}
	say := speechCall{method: svc.SpeechSay, params: map[string]any{"text": text, "lang": c.speechLang(), "interrupt": interrupt},
		line: r.spoken, text: tts.Line(text)}
	if !c.toSpeech(say) {
		c.log.Printf("screen reader: the speech service is behind; %q dropped", text)
	}
}

// spokenText is text as speak hands it to the speech service.
func spokenText(text string) string { return strings.TrimSpace(spokenEmoji(text)) }

// speechCall is a call to audiod's speech service; a line has the number
// speak gave it and its text as the service keeps it.
type speechCall struct {
	method string
	params any
	line   int
	text   string
}

// toSpeech queues a call to the speech service; false: the queue is full.
func (c *Core) toSpeech(s speechCall) bool {
	// One at a time, in order: a line that waits must not overtake the
	// one it waits behind, nor a stop the line it stops.
	if c.a11y.speech == nil {
		c.a11y.speech = make(chan speechCall, 64)
		go c.speechCalls(c.a11y.speech)
	}
	select {
	case c.a11y.speech <- s:
		return true
	default:
		return false
	}
}

// speechCalls makes the calls to the speech service and tells the loop
// when its engine is stuck or failed a line (speechFailed), and when it
// says one again after that. An answer that is not the service's (no
// audiod) tells nothing.
func (c *Core) speechCalls(calls <-chan speechCall) {
	// down: the last line's answer told a failure; failedAt: the newest
	// failure speech.state listed, once it was seen.
	var down, seen bool
	var failedAt time.Time
	for s := range calls {
		var st tts.State
		err := c.audioRPC(s.method, s.params, &st)
		if s.line == 0 {
			continue
		}
		stuck := err != nil && err.Error() == tts.ErrStuck.Error()
		if err != nil && !stuck && c.audioRPC(svc.SpeechState, nil, &st) != nil {
			continue
		}
		// A line queued before this one failed since the last answer.
		before := false
		if n := len(st.Failed); !stuck && n > 0 && st.Failed[n-1].At.After(failedAt) {
			before, failedAt = seen, st.Failed[n-1].At
		}
		seen = seen || !stuck
		switch line := s.line; {
		case stuck || err != nil && lineFailed(st, s.text):
			down = true
			c.Post(func() { c.speechFailed(line) })
		case err == nil && (st.Stuck || before):
			down = true
			c.Post(func() { c.speechFailed(0) })
		case err == nil && down:
			down = false
			c.Post(func() { c.a11y.speechDown = false })
		}
	}
}

// lineFailed: the speech service's engine is stuck, or the last time it
// was given text it failed it.
func lineFailed(st tts.State, text string) bool {
	f, failed := lastWith(st.Failed, text)
	s, said := lastWith(st.Said, text)
	return st.Stuck || failed && (!said || f.At.After(s.At))
}

// lastWith is the newest of us with text.
func lastWith(us []tts.Utterance, text string) (tts.Utterance, bool) {
	for i := len(us) - 1; i >= 0; i-- {
		if us[i].Text == text {
			return us[i], true
		}
	}
	return tts.Utterance{}, false
}

// speechFailed: the speech service's engine is stuck or failed a line,
// the one speak numbered line if it was that. A reading aloud of that line
// ends stopped, and its user is told; the screen reader's user is told
// once, until the engine says a line again.
func (c *Core) speechFailed(line int) {
	told := c.a11y.speechDown
	c.a11y.speechDown = true
	s := c.a11y.aloud
	reading := line != 0 && s.app != nil && s.spoken == line
	if reading {
		c.endAloud(ui.SpeechStopped, true)
	}
	if reading || !told && c.settings.A11y.Reader {
		c.speechNotice()
	}
}

// speechNotice tells the user, without speech, that speech is not
// available: a toast, and a vibration where the phone has a motor.
func (c *Core) speechNotice() {
	c.showToast(tr.T("Speech is not available right now"))
	c.vibrateMS(speechBuzz)
}

// readScreen reads what changed since it last looked (each Render): the
// page or dialog, the focus, the focused item's state, a toast, a banner.
func (c *Core) readScreen() {
	a := c.settings.A11y
	if !a.Reader || c.BootProgress() >= 0 {
		return
	}
	r := &c.a11y.reader
	place, title, focus, item := c.readerView()
	heading, own := c.readerHeading()
	mode, highlit := c.imeSpoken()
	live := c.liveLines()
	toast, banner := "", ""
	if c.toast != nil {
		toast = c.toast.body
	}
	if b := c.bannerUp(); b != nil {
		banner = joinSpoken(b.title, b.body)
	}
	added := func(was spokenItem) string {
		if was.edit && item.edit && len(item.value) > len(was.value) && strings.HasPrefix(item.value, was.value) {
			return item.value[len(was.value):]
		}
		return ""
	}
	_, symbols := c.topOverlay().(*symOverlay)
	_, menu := c.topOverlay().(*menuOverlay)
	if !a.OnDemand {
		typed := false
		// A page or menu, or a group the focus goes into, is said under
		// its heading; a heading with the focus is said as itself.
		group := heading
		if own || place == r.place && heading == r.heading {
			group = ""
		}
		back := place != r.place && place == r.beneath.place && focus == r.beneath.focus
		switch {
		case back && r.beneath.symbols && added(r.beneath.item) != "":
			// Back from the symbol table: what it put in, not the page.
			c.speak(spokenMark(added(r.beneath.item)), true)
			typed = true
		case back && deleted(r.beneath.item, item) != "":
			// Back from a menu's Cut: what it took out, not the page.
			c.speak(spokenMark(deleted(r.beneath.item, item)), true)
		case place != r.place:
			// Just turned on, it lets "Screen reader on" finish.
			c.speak(joinSpoken(title, underTitle(title, group), item.String()), r.place != "")
		case symbols && title != r.title:
			// The symbol table turned a page: its name, as it opened.
			c.speak(joinSpoken(title, item.String()), true)
		case focus != r.focus || item.label != r.item.label:
			c.speak(joinSpoken(group, item.String()), true)
		case added(r.item) != "":
			c.speak(spokenMark(added(r.item)), true)
			typed = true
		case deleted(r.item, item) != "":
			c.speak(spokenMark(deleted(r.item, item)), true)
		case item.edit && r.item.edit && item.value == r.item.value && (item.caret != r.item.caret || item.anchor != r.item.anchor):
			c.speak(caretSpoken(r.item, item), true)
		case item != r.item:
			c.speak(joinSpoken(item.state, item.place), true)
		}
		if mode != r.mode && r.mode != "" && place == r.place && focus == r.focus {
			c.speak(mode, true)
		}
		if typed || highlit == "" {
			r.described = nil
		}
		if highlit != "" && highlit != r.ime {
			// After what the key put in, not over it: OK takes it.
			c.speak(r.spokenCandidate(highlit), !typed)
		}
		// A new page reads its title and focus only.
		for i, l := range live {
			if place == r.place && l != "" && (i >= len(r.live) || l != r.live[i]) {
				c.speak(l, false)
			}
		}
		if toast != "" && toast != r.toast {
			c.speak(toast, false)
		}
		if banner != "" && banner != r.banner {
			c.speak(tr.T("Notification: %s", banner), false)
		}
	}
	if place != r.place {
		r.beneath.place = ""
		if symbols || menu {
			r.beneath.place, r.beneath.focus, r.beneath.item, r.beneath.symbols = r.place, r.focus, r.item, symbols
		}
	}
	r.place, r.title, r.focus, r.item, r.toast, r.banner, r.live = place, title, focus, item, toast, banner, live
	r.mode, r.ime = mode, highlit
	r.heading = heading
}

// imeSpoken is the input method on the focused field as the reader says
// it: its mode, and the letter a multi-tap key is on or the candidate,
// pinyin or mark highlighted in the bar the keys are on (a keyboard's
// suggestions after a commit only once ▶ is on them).
func (c *Core) imeSpoken() (mode, highlit string) {
	if _, n := c.imeTarget(); n == nil {
		return "", ""
	}
	if c.ime.Tapping() {
		return c.ime.Indicator(), c.ime.Preedit()
	}
	if c.ime.Active() {
		for _, row := range c.ime.Rows() {
			if row.Active && row.Sel >= 0 && row.Sel < len(row.Items) {
				highlit = row.Items[row.Sel]
			}
		}
	}
	return c.ime.Indicator(), highlit
}

// liveLines are the lines of the page in front with the live role, as the
// reader says them, in the page's order; none under a dialog or menu.
func (c *Core) liveLines() []string {
	v := c.current().top()
	if len(c.overlays) > 0 || v == nil {
		return nil
	}
	var out []string
	for i := range v.S.Body {
		if n := &v.S.Body[i]; n.Role == ui.RoleLive {
			out = append(out, firstNonEmpty(n.A11yLabel, joinSpoken(n.Title, n.Text, n.Subtitle)))
		}
	}
	return out
}

// readerHeading is the heading of the group the focused node is in on the
// page in front: the words of the nearest node at or above it that is a
// section (with the heading role or without: a section's words head its
// group) or has the heading role; none above the page's first one, under
// a rule (a section without words) or a dialog. In a system menu it is
// the header the chosen entry is listed under: its group, which the frame
// heads each run of entries with. own: the focused node is that heading.
func (c *Core) readerHeading() (heading string, own bool) {
	if n := len(c.overlays); n > 0 {
		if m, ok := c.overlays[n-1].(*menuOverlay); ok {
			if vis := m.visible(); m.sel >= 0 && m.sel < len(vis) {
				return vis[m.sel].group, false
			}
		}
		return "", false
	}
	v := c.current().top()
	if v == nil || v.focused() == nil {
		return "", false
	}
	at := v.indexOf(v.focus)
	for i := at; i >= 0; i-- {
		if n := &v.S.Body[i]; n.Kind == ui.KindSection && n.Role == "" || n.Role == ui.RoleHeading {
			return firstNonEmpty(n.A11yLabel, joinSpoken(n.Title, n.Text, n.Subtitle)), i == at
		}
	}
	return "", false
}

// underTitle is a heading said right after the title of its page or menu:
// none where it only says the title again (the command palette's group
// Commands, Clock's Alarms), the two compared as the reader says them.
func underTitle(title, heading string) string {
	if spokenText(heading) == spokenText(title) {
		return ""
	}
	return heading
}

// readNow reads the page, dialog or menu, the group of the focused item
// or chosen entry, and the item (on demand).
func (c *Core) readNow() {
	_, title, _, item := c.readerView()
	heading, own := c.readerHeading()
	if own {
		heading = ""
	}
	c.speak(joinSpoken(title, underTitle(title, heading), item.String()), true)
}

// readerView is where the reader is: the page or dialog (a key that
// changes with it), its title, the focused node's key and how it is said.
func (c *Core) readerView() (place, title, focus string, item spokenItem) {
	if n := len(c.overlays); n > 0 {
		return c.readOverlay(c.overlays[n-1])
	}
	a := c.current()
	v := a.top()
	if v == nil {
		return "app:" + a.M.ID, a.M.Name, "", spokenItem{}
	}
	place = a.M.ID + "/" + v.S.ID
	title = v.S.Title
	if title == "" {
		title = a.M.Name
	}
	if a.system && v.S.ID == "sys.idle" {
		in := c.idleInfo()
		return place, joinSpoken(tr.T("Standby"), in.Time, in.Date, in.Operator), "", spokenItem{}
	}
	n := v.focused()
	if n == nil {
		return place, title, "", spokenItem{}
	}
	// The place among what the keys move through, which a node without an
	// ID is not.
	fs := v.focusables()
	item = c.speakNode(v, n)
	if len(fs) > 1 {
		item.place = tr.T("item %d of %d", slices.Index(fs, v.indexOf(n.ID))+1, len(fs))
	}
	return place, title, n.ID, item
}

// speakNode is how the reader says a node: its words (its own label for
// the reader first), what it is, its state.
func (c *Core) speakNode(v *View, n *ui.Node) spokenItem {
	var s spokenItem
	s.label = n.A11yLabel
	switch n.Kind {
	case ui.KindInput:
		if s.label == "" {
			s.label = n.Placeholder
		}
		s.role = tr.T("edit box")
		val := c.inputText(v, n)
		switch {
		case n.Secret && val != "":
			s.state = tr.T("%d characters entered", charCount(val))
		case val != "":
			s.state = val
		default:
			s.state = tr.T("empty")
		}
		if !n.Secret {
			s.edit, s.value = true, val
			s.caret, s.anchor, s.edited = v.caretIn(n.ID, val)
		}
	case ui.KindButton:
		if s.label == "" {
			s.label = n.Text
		}
		s.role = tr.T("button")
	case ui.KindProgress:
		if s.label == "" {
			s.label = n.Text
		}
		s.role = tr.T("progress bar")
		s.state = fmt.Sprintf("%d%%", int(clampFrac(n.Fraction)*100+0.5))
	case ui.KindMedia, ui.KindImage, ui.KindCanvas, ui.KindWeb:
		if s.label == "" {
			s.label = joinSpoken(n.Label, n.Title)
		}
		s.role = map[string]string{ui.KindMedia: tr.T("video"), ui.KindImage: tr.T("picture"), ui.KindCanvas: tr.T("picture"), ui.KindWeb: tr.T("web page")}[n.Kind]
	default:
		if s.label == "" {
			s.label = joinSpoken(n.Title, n.Text, n.Subtitle)
		}
		if n.Role == "" {
			s.state = joinSpoken(n.Trailing, n.Badge)
		}
		if n.Wifi != nil {
			s.state = joinSpoken(s.state, wifiSpoken(n.Wifi))
		}
	}
	switch n.Role {
	case ui.RoleSwitch:
		s.role, s.state = tr.T("switch"), map[bool]string{true: tr.T("on"), false: tr.T("off")}[n.Checked]
	case ui.RoleCheckbox:
		s.role, s.state = tr.T("checkbox"), map[bool]string{true: tr.T("checked"), false: tr.T("not checked")}[n.Checked]
	case ui.RoleRadio:
		s.role, s.state = tr.T("radio button"), map[bool]string{true: tr.T("selected"), false: tr.T("not selected")}[n.Checked]
	case ui.RoleButton:
		s.role = tr.T("button")
	case ui.RoleLink:
		s.role = tr.T("link")
	case ui.RoleHeading:
		s.role = tr.T("heading")
	}
	return s
}

// readOverlay is how the reader says a system dialog or menu: its title
// and text, and the menu entry or button chosen.
func (c *Core) readOverlay(o overlay) (place, title, focus string, item spokenItem) {
	place = fmt.Sprintf("overlay:%d", c.overlaySerial[o])
	if a, ok := o.(*anrOverlay); ok {
		o = &a.confirmOverlay
	}
	var f *FrameOverlay
	switch o := o.(type) {
	case *scanOverlay:
		f = &FrameOverlay{Title: tr.T("Scan · System camera")}
	case *captureOverlay:
		f = &FrameOverlay{Title: tr.T("Take a photo · System camera")}
	case *pickerOverlay:
		// Its frame draws thumbnails.
		f = &FrameOverlay{Title: tr.T("Choose a photo · System album")}
		if o.sel >= 0 && o.sel < len(o.items) {
			item.label = o.items[o.sel].Name
			item.place = tr.T("item %d of %d", o.sel+1, len(o.items))
			focus = fmt.Sprint(o.sel)
		}
	case *confirmOverlay:
		f = o.frame(c)
		yes, no := o.labels()
		f.Footer = []string{tr.T("OK: %s; Back: %s", yes, no)}
	default:
		f = o.frame(c)
	}
	lines := append([]string{f.Title}, f.Lines...)
	if f.Digits != "" {
		lines = append(lines, strings.Join(strings.Split(f.Digits, ""), " "))
	}
	if f.Warn != "" {
		lines = append(lines, f.Warn)
	}
	title = joinSpoken(append(lines, f.Footer...)...)
	var entries []FrameMenuItem
	for _, it := range f.Items {
		if !it.Header {
			entries = append(entries, it)
		}
	}
	_, symbols := o.(*symOverlay)
	for i, it := range entries {
		if it.Sel {
			label := it.Text
			if symbols {
				label = spokenMark(label)
			}
			item = spokenItem{label: label, place: tr.T("item %d of %d", i+1, len(entries))}
			focus = fmt.Sprint("item:", i)
		}
	}
	if _, confirm := o.(*confirmOverlay); !confirm && focus == "" && len(f.Choices) > 0 && f.Choice >= 0 && f.Choice < len(f.Choices) {
		item = spokenItem{label: f.Choices[f.Choice], role: tr.T("button")}
		focus = fmt.Sprint("choice:", f.Choice)
	}
	if f.Note != "" {
		item.state = joinSpoken(item.state, f.Note)
	}
	if f.PIN[1] > 0 {
		item.state = joinSpoken(item.state, tr.T("%d of %d digits entered", f.PIN[0], f.PIN[1]))
	}
	return place, title, focus, item
}

// spokenSince is the lines asked for after line n (numbers from 1), and
// the number of the last.
func (c *Core) spokenSince(n int) ([]string, int) {
	r := &c.a11y.reader
	var out []string
	for _, l := range r.said {
		if l.n > n {
			out = append(out, l.text)
		}
	}
	return out, r.spoken
}

// speechHas: phone-audiod's speech service said the line (selftest).
func (c *Core) speechHas(text string) bool {
	var st tts.State
	if c.audioRPC(svc.SpeechState, nil, &st) != nil {
		return false
	}
	for _, u := range st.Said {
		if u.Text == text {
			return true
		}
	}
	return false
}
