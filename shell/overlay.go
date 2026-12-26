package shell

import (
	"slices"
	"strings"
	"time"
	"unicode"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// Overlays are system UI. Apps can neither draw over them nor read the keys
// they receive; this is what makes permission prompts, payment confirmation
// and the scanner trustworthy.
type overlay interface {
	render(c *Core, can *cv.Canvas)
	frame(c *Core) *FrameOverlay
	key(c *Core, k Key)
}

type menuEntry struct {
	group, label, key string
	// find is the untruncated text the palette matches against; labels are
	// shortened for the screen.
	find string
	// name is the label without its count (system entries), as a screen's
	// own action that does the same is labelled.
	name string
	// search: listed only once something is typed (the apps' commands,
	// Settings has one per row).
	search bool
	run    func()
	// options, if set, opens the entry's own options on the left softkey
	// (Tab), which otherwise moves down.
	options func()
}

type menuOverlay struct {
	title   string
	entries []menuEntry
	sel     int
	palette bool
	query   string
	// onCancel runs when the menu is closed without a choice.
	onCancel func()
	// dial: on the standby screen of a keyboard with an Fn layer, the entry
	// that calls the number the query's keys stand for; the call key runs it.
	dial func(query string) (menuEntry, bool)
	// trust: a choice in it pays (the quick card view; refusesInjected).
	trust bool
	// power: the power menu, which the power key closes or, on a phone of
	// buttons only, answers (keys.go); tapped: a tap chose from it.
	power, tapped bool
	// anchor: the body node of the page on top that a choice row's menu
	// opens at (openChoices).
	anchor string
}

func (c *Core) openMenu(a *App, v *View, palette bool) {
	var es []menuEntry
	node := v.focused()
	checked := -1
	if node != nil {
		// The row's name heads its actions in the system's menu: an app's
		// named as the system's dialogs are has the app's name in front.
		group := nodeLabel(node)
		if !a.system && reservedTitle(group) {
			group = tr.T("%s: %s", a.M.Name, group)
		}
		for _, act := range node.Actions {
			if act.Hidden {
				continue
			}
			act := act
			if act.Checked && checked < 0 {
				checked = len(es)
			}
			es = append(es, menuEntry{group: cv.Truncate(group, 16), label: actionLabel(act), key: keyLabel(act.Key), find: nodeLabel(node), run: func() { c.invoke(a, v, node, act) }})
		}
	}
	for _, act := range v.S.Actions {
		if act.Hidden {
			continue
		}
		act := act
		es = append(es, menuEntry{group: tr.T("This page"), label: act.Label, key: keyLabel(act.Key), run: func() { c.invoke(a, v, node, act) }})
	}
	// The system's editing comes after the app's own actions, so their
	// first stays OK alone on a 9-key pad (Messages' Read aloud) whatever
	// the clipboard or the field holds; Paste keeps its key from an action
	// on the same key.
	if !a.system {
		var edit []menuEntry
		if e, ok := c.pasteEntry(v, node); ok {
			for i := range es {
				if es[i].key == e.key {
					es[i].key = ""
				}
			}
			edit = append(edit, e)
		}
		if !palette {
			edit = append(edit, c.editEntries(v, node)...)
		}
		edit = append(edit, c.webHintEntries(a, v, node)...)
		es = append(es, edit...)
	}
	if palette {
		for i := range v.S.Body {
			n := &v.S.Body[i]
			// App tiles on system screens are covered by the Apps entries.
			if a.system && strings.HasPrefix(n.ID, "app:") {
				continue
			}
			if n.Focusable() && n.ID != "" && n.ID != v.focus {
				// By ID: the app may update the page while the palette is open.
				id := n.ID
				es = append(es, menuEntry{group: tr.T("Go to"), label: cv.Truncate(nodeLabel(n), 20), find: nodeLabel(n), run: func() {
					if i := v.indexOf(id); i >= 0 {
						v.focus, v.focusIdx, v.ensure, v.stick = id, i, true, false
					}
				}})
			}
		}
	}
	if palette {
		for _, x := range c.apps {
			if c.appHidden(x) {
				continue
			}
			x := x
			es = append(es, menuEntry{group: tr.T("Apps"), label: x.M.Name, run: func() {
				c.sys.stack = c.sys.stack[:1]
				c.Launch(x, "")
			}})
		}
		// Commands the apps contribute (R12): open the app at that place.
		for _, x := range c.apps {
			if c.appHidden(x) {
				continue
			}
			for _, cmd := range x.M.Commands {
				if c.lidOnly(x, cmd) {
					continue
				}
				x, cmd := x, cmd
				es = append(es, menuEntry{group: tr.T("Commands"), label: x.M.Name + " · " + cmd.Label, search: true, run: func() {
					c.sys.stack = c.sys.stack[:1]
					c.Launch(x, cmd.Arg)
				}})
			}
		}
	}
	// The system entries, less what this screen already offers (the idle
	// screen has its own Menu, Switch apps and Notification center).
	have := map[string]bool{}
	for _, e := range es {
		have[e.label] = true
	}
	for _, e := range c.globalEntries() {
		if !have[firstNonEmpty(e.name, e.label)] {
			es = append(es, e)
		}
	}
	m := &menuOverlay{title: tr.T("Options"), entries: es}
	if palette {
		m.title, m.palette = tr.T("Commands"), true
	} else if checked >= 0 {
		m.sel = checked
	}
	c.pushOverlay(m)
}

// actionLabel is a node's action as its menu lists it: the value in
// force of a choice row ticked (ui.Action.Checked).
func actionLabel(act ui.Action) string {
	if act.Checked {
		return "✓ " + act.Label
	}
	return act.Label
}

// openChoices opens the menu of a choice row, node on page v, on OK or a
// tap (a finger's, a pointer's click): its actions are a setting's values,
// none primary, the one in force checked (ui.Action.Checked), at most
// ui.ChoiceMenuMax; one with more opens the Options menu, which has the
// screen's height to scroll in. The menu lists those values only, under
// the row's title, opens on the one in force and at the row (the frame's
// overlay anchor): a popover by it, the row still showing, in place of
// the Options menu of the row, the page and the system, which the menu
// key still opens; an app's row titled as the system's dialogs are has the
// app's name in front, as its screens have (reservedTitle). False for any
// other row.
func (c *Core) openChoices(a *App, v *View, node *ui.Node) bool {
	if node.PrimaryAction() != nil {
		return false
	}
	var es []menuEntry
	sel := -1
	for _, act := range node.Actions {
		if act.Hidden {
			continue
		}
		act := act
		if act.Checked && sel < 0 {
			sel = len(es)
		}
		es = append(es, menuEntry{label: actionLabel(act), key: keyLabel(act.Key), run: func() { c.invoke(a, v, node, act) }})
	}
	if sel < 0 || len(es) > ui.ChoiceMenuMax {
		return false
	}
	title := nodeLabel(node)
	if !a.system && reservedTitle(title) {
		title = tr.T("%s: %s", a.M.Name, title)
	}
	c.pushOverlay(&menuOverlay{title: title, entries: es, sel: sel, anchor: node.ID})
	return true
}

func nodeLabel(n *ui.Node) string {
	for _, s := range []string{n.Title, n.Text, n.Label, n.Placeholder, n.ID} {
		if s != "" {
			return s
		}
	}
	return n.Kind
}

func (c *Core) globalEntries() []menuEntry {
	var es []menuEntry
	if top := c.current().top(); !c.current().system || top == nil || top.S.ID != "sys.idle" {
		// During a call the end key ends it instead.
		key := "F4"
		if c.liveCell() != nil {
			key = ""
		}
		es = append(es, menuEntry{group: tr.T("System"), label: tr.T("Back to the standby screen"), key: key, run: c.GoHome})
	}
	es = append(es, []menuEntry{
		{group: tr.T("System"), label: tr.T("Menu"), run: func() { c.GoHome(); c.openSystem("sys.menu") }},
		{group: tr.T("System"), label: tr.T("Switch apps"), key: "F3", run: func() { c.openSystem("sys.tasks") }},
		{group: tr.T("System"), label: tr.T("Notification center (%d)", len(c.notifs)), name: tr.T("Notification center"), run: func() { c.openSystem("sys.notifs") }},
	}...)
	if s := c.nowPlaying(); s != nil {
		label := tr.T("Pause “%s”", c.mediaTitle(*s))
		if s.State == ui.PlayPaused {
			label = tr.T("Resume “%s”", c.mediaTitle(*s))
		}
		es = append(es, menuEntry{group: tr.T("System"), label: label, run: c.toggleMedia})
	}
	if e, ok := c.outputEntry(); ok {
		es = append(es, e)
	}
	away := c.cellToReturnTo() != nil && !c.cellOnScreen()
	for _, ci := range c.calls {
		if c.fg != ci.app || !ci.onCallScreen(c) {
			away = true
		}
	}
	if away {
		es = append([]menuEntry{{group: tr.T("System"), label: tr.T("Back to call"), key: "R", run: func() { c.returnToCall() }}}, es...)
	}
	return es
}

func (m *menuOverlay) visible() []menuEntry {
	if m.query == "" {
		var out []menuEntry
		for _, e := range m.entries {
			if !e.search {
				out = append(out, e)
			}
		}
		return out
	}
	var exact, out []menuEntry
	q := strings.ToLower(m.query)
	for _, e := range m.entries {
		switch {
		case strings.TrimSpace(strings.ToLower(e.label)) == strings.TrimSpace(q):
			// The app (or row) of exactly that name before the rows that
			// merely mention it, such as its notifications on the idle screen.
			exact = append(exact, e)
		case strings.Contains(strings.ToLower(e.label), q) || strings.Contains(strings.ToLower(e.group), q) || strings.Contains(strings.ToLower(e.find), q):
			out = append(out, e)
		}
	}
	all := append(exact, out...)
	// Last unless nothing else matches: OK should not dial what was meant
	// as a name.
	if m.dial != nil {
		if e, ok := m.dial(m.query); ok {
			all = append(all, e)
		}
	}
	return all
}

func (m *menuOverlay) key(c *Core, k Key) {
	vis := m.visible()
	switch k.Name {
	case KeyEsc:
		c.popOverlay(m)
		if m.onCancel != nil {
			m.onCancel()
		}
	case KeyUp:
		m.sel = max(0, m.sel-1)
	case KeyDown, KeyTab:
		if k.Name == KeyTab && m.sel < len(vis) && vis[m.sel].options != nil {
			vis[m.sel].options()
			return
		}
		m.sel = max(0, min(len(vis)-1, m.sel+1))
	case KeyFirst:
		m.sel = 0
	case KeyLast:
		m.sel = max(0, len(vis)-1)
	case KeyEnter:
		if m.sel < len(vis) {
			c.popOverlay(m)
			vis[m.sel].run()
		}
	case KeyCall:
		if m.dial != nil {
			if e, ok := m.dial(m.query); ok {
				c.popOverlay(m)
				e.run()
			}
		}
	case KeyBackspace:
		if m.palette && m.query != "" {
			r := []rune(m.query)
			m.query, m.sel = string(r[:len(r)-1]), 0
		}
	case KeyRunes:
		if m.palette {
			m.query, m.sel = m.query+string(k.Runes), 0
			return
		}
		for _, e := range vis {
			if e.key != "" && e.key == string(k.Runes) {
				c.popOverlay(m)
				e.run()
				return
			}
		}
		// Not an entry's key: on a keyboard, the next entry starting with
		// that letter (listkeys.go).
		if c.ime.Keypad() == ime.QWERTY && len(k.Runes) == 1 {
			if i := nextInitial(len(vis), m.sel, func(j int) string { return vis[j].label }, k.Runes[0]); i >= 0 {
				m.sel = i
			}
		}
	}
}

func (m *menuOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	vis := m.visible()
	type menuRow struct {
		header    bool
		text, key string
		idx       int
	}
	var rows []menuRow
	last := ""
	for i, e := range vis {
		if e.group != last {
			rows = append(rows, menuRow{header: true, text: e.group, idx: -1})
			last = e.group
		}
		rows = append(rows, menuRow{text: e.label, key: e.key, idx: i})
	}
	extra := 2
	if m.palette {
		extra = 3
	}
	maxRows := H - 4 - extra
	start := 0
	for i, r := range rows {
		if r.idx == m.sel && i >= maxRows {
			start = i - maxRows + 1
		}
	}
	shown := rows[start:min(len(rows), start+maxRows)]
	h := len(shown) + extra
	if len(vis) == 0 {
		h++
	}
	y0 := H - 1 - h
	s := st(colFG, colMenu)
	can.Box(1, y0, W-2, h, st(colDim, colMenu), false)
	can.Text(3, y0, " "+m.title+" ", bold(s), W-6)
	y := y0 + 1
	if m.palette {
		can.Text(3, y, "/ "+m.query+"▏", st(colAccent, colMenu), W-6)
		y++
	}
	for _, r := range shown {
		if r.header {
			can.Text(3, y, r.text, st(colDim, colMenu), W-6)
		} else {
			rs := s
			if r.idx == m.sel {
				rs = bold(st(colFG, colMenuSel))
				can.Fill(2, y, W-4, 1, rs)
			}
			kw := max(4, cv.StringWidth(r.key))
			can.Text(4, y, cv.Truncate(r.text, W-8-kw), rs, W-8-kw)
			if r.key != "" {
				can.Text(W-4-cv.StringWidth(r.key), y, r.key, st(colDim, rs.BG), kw)
			}
		}
		y++
	}
	if len(vis) == 0 {
		can.Text(4, y, tr.T("(No match)"), st(colDim, colMenu), W-8)
	}
}

type confirmOverlay struct {
	text  string
	onYes func()
	onNo  func()
	// yes and no label the two choices (default Confirm, Cancel).
	yes, no string
	// trust: answering it grants, unlocks or trusts (refusesInjected);
	// secret: it shows a pairing code, masked in screenshots (secureScreen);
	// power: it asks again for the power menu's choice, and closes with
	// the screen as the menu does (keys.go).
	trust, secret, power bool
}

func (o *confirmOverlay) labels() (string, string) {
	yes, no := o.yes, o.no
	if yes == "" {
		yes = tr.T("Confirm")
	}
	if no == "" {
		no = tr.T("Cancel")
	}
	return yes, no
}

func (o *confirmOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		c.popOverlay(o)
		o.onYes()
	case KeyEsc:
		c.popOverlay(o)
		if o.onNo != nil {
			o.onNo()
		}
	}
}

func (o *confirmOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	var lines []string
	for _, part := range strings.Split(o.text, "\n") {
		lines = append(lines, cv.Wrap(part, W-8)...)
	}
	h := len(lines) + 4
	y0 := (H - h) / 2
	can.Box(2, y0, W-4, h, st(colWarn, colMenu), false)
	for i, l := range lines {
		can.Text(4, y0+1+i, l, bold(st(colFG, colMenu)), W-8)
	}
	yes, no := o.labels()
	can.Text(4, y0+h-2, "Enter "+yes+" · Esc "+no, st(colDim, colMenu), W-8)
}

// permOverlay asks for runtime consent; the app name comes from the signed
// manifest, never from the requesting app.
type permOverlay struct {
	app      *App
	origin   string
	purposes map[string]string
	perms    []string
	yes      bool
	decide   func(bool)
	// location: the location is asked for, and the dialog offers it
	// precise, approximate (an area of about 2 km), or not at all
	// (Android 12); approxOnly: the app asked for no more than the
	// approximate one, the only kind offered. approx is the kind chosen.
	location, approxOnly, approx bool
	// always: the location all the time is asked for, a step of its own
	// after the location while in use (Android 11, iOS): all the time, or
	// only while in use, which is selected first.
	always bool
	// web: a web page asks (origin is its webOrigin): the dialog gives its
	// host's purposes, and offers to allow it this time only (Android 11,
	// the browsers), thisTime that answer selected: the precise location
	// then, unless the page asked for the approximate one only.
	web, thisTime bool
}

// choices are the dialog's answers, in order, and the one selected.
func (o *permOverlay) choices() ([]string, int) {
	if o.always {
		return []string{tr.T("Always"), tr.T("Only while in use")}, map[bool]int{true: 0, false: 1}[o.yes]
	}
	var names []string
	sel := 0
	switch {
	case !o.location:
		names = []string{tr.T("Allow")}
	case o.approxOnly:
		names = []string{tr.T("Approximate")}
	default:
		names = []string{tr.T("Precise"), tr.T("Approximate")}
		sel = map[bool]int{false: 0, true: 1}[o.approx]
	}
	if o.web {
		names = append(names, tr.T("This time only"))
		if o.thisTime {
			sel = len(names) - 1
		}
	}
	names = append(names, tr.T("Deny"))
	if !o.yes {
		sel = len(names) - 1
	}
	return names, sel
}

// move selects the answer step places on, round the ends.
func (o *permOverlay) move(step int) {
	names, sel := o.choices()
	sel = (sel + step + len(names)) % len(names)
	o.yes = sel < len(names)-1
	o.thisTime = o.web && !o.always && sel == len(names)-2
	switch {
	case o.thisTime:
		o.approx = o.approxOnly
	case o.location && !o.approxOnly && o.yes:
		o.approx = sel == 1
	}
}

// note is what the dialog says of the location's precision, or of all the
// time.
func (o *permOverlay) note() string {
	switch {
	case o.always:
		return tr.T("Settings can change this")
	case !o.location:
		return ""
	case o.approxOnly:
		return tr.T("Only a 2 km area")
	}
	return tr.T("Approximate: a 2 km area")
}

// label gives the purpose of whoever asks: the app's own from its manifest,
// or, for a mini-program it hosts, the one the host passed on for it
// (never the host's own: that is not the mini-program's reason). A web
// page names none of its own: the host's says why it lets pages ask (the
// browser's, for the location).
func (o *permOverlay) label(p string) string {
	why := o.app.M.Purposes[p]
	if o.origin != "" && !o.web {
		why = o.purposes[p]
	}
	if why == "" || len([]rune(why)) > ui.MaxPurpose {
		return permLabel(p)
	}
	return tr.T("%s: %s", permLabel(p), why)
}

func (o *permOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyLeft, KeyUp:
		o.move(-1)
	case KeyRight, KeyDown, KeyTab:
		o.move(1)
	case KeyEnter:
		c.popOverlay(o)
		o.decide(o.yes)
	case KeyEsc:
		c.popOverlay(o)
		o.decide(false)
	}
}

// whoLine is the dialog's line naming who asks: the app, or a mini-program
// in it by its origin, as its host gives it; and its FrameQuote.
func (o *permOverlay) whoLine() (string, FrameQuote) {
	name := promptLine(o.app.M.Name, promptName)
	if o.origin != "" {
		return quoted(func(q func(string) string) string {
			return tr.T("In “%s”: “%s”", q(name), q(promptLine(originName(o.origin), maxOrigin)))
		})
	}
	return quoted(func(q func(string) string) string { return tr.T("“%s” asks to use:", q(name)) })
}

// grantLine is a mini-program's dialog's line naming the app the
// permission goes to, and its FrameQuote.
func (o *permOverlay) grantLine() (string, FrameQuote) {
	return quoted(func(q func(string) string) string {
		return tr.T("Asks to use (granted to “%s”):", q(promptLine(o.app.M.Name, promptName)))
	})
}

// quoteLines is a line quoting apps' or the store's texts in lines of w
// cells: one where it fits; else wrapped by its spans (canvas.WrapQuote)
// or, where it cannot be, one as cutQuote cuts it.
func quoteLines(line string, q FrameQuote, w int) []string {
	if cv.StringWidth(line) <= w {
		return []string{line}
	}
	if lines := cv.WrapQuote(line, q.Spans, w); lines != nil {
		return lines
	}
	return []string{cutQuote(line, q.Keep, w)}
}

func (o *permOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	who, q := o.whoLine()
	heads := quoteLines(who, q, W-8)
	if o.origin != "" {
		grant, q := o.grantLine()
		heads = append(heads, quoteLines(grant, q, W-8)...)
	}
	var note []string
	if n := o.note(); n != "" {
		note = cv.Wrap(n, W-10)
	}
	// What is asked for, and why, shows whole.
	var items []string
	for _, p := range o.perms {
		for i, l := range cv.Wrap(o.label(p), W-12) {
			items = append(items, map[bool]string{true: "· ", false: "  "}[i == 0]+l)
		}
	}
	names, sel := o.choices()
	// The answers side by side, centred in the box; the longest cut short
	// while they do not fit inside it. A web page's, one more, stand one
	// under another instead.
	const gap = 1
	inside := W - 6
	labels := make([]string, len(names))
	widths, total := make([]int, len(names)), gap*(len(names)-1)
	for i, name := range names {
		widths[i] = cv.StringWidth(name)
		total += widths[i] + 2
	}
	stacked := o.web && total > inside
	h := len(items) + len(note) + 5 + len(heads)
	if stacked {
		h += len(names) - 1
	}
	y0 := (H - h) / 2
	bs := st(colFG, colTrustBG)
	can.Box(2, y0, W-4, h, st(colTrusted, colTrustBG), true)
	can.Text(4, y0+1, tr.T("■ System permission"), bold(st(colTrusted, colTrustBG)), W-8)
	for i, l := range heads {
		can.Text(4, y0+2+i, l, bs, W-8)
	}
	for i, l := range items {
		can.Text(6, y0+2+len(heads)+i, l, bold(bs), W-10)
	}
	for i, l := range note {
		can.Text(6, y0+2+len(heads)+len(items)+i, l, st(colDim, colTrustBG), W-10)
	}
	style := func(i int) cv.Style {
		switch {
		case i == sel && i == len(names)-1 && !o.always:
			return bold(st(colBG, colDanger))
		case i == sel:
			return bold(st(colBG, colOK))
		}
		return st(colFG, colMenu)
	}
	if stacked {
		for i, name := range names {
			label := " " + cv.Truncate(name, inside-2) + " "
			w := cv.StringWidth(label)
			can.Text(max(3, (W-w)/2), y0+h-1-len(names)+i, label, style(i), w)
		}
		return
	}
	for total > inside {
		long := 0
		for i := range widths {
			if widths[i] > widths[long] {
				long = i
			}
		}
		if widths[long] <= 1 {
			break
		}
		widths[long]--
		total--
	}
	total = gap * (len(names) - 1)
	for i, name := range names {
		labels[i] = " " + cv.Truncate(name, widths[i]) + " "
		total += cv.StringWidth(labels[i])
	}
	x, y := max(3, (W-total)/2), y0+h-2
	for i, label := range labels {
		w := cv.StringWidth(label)
		can.Text(x, y, label, style(i), w)
		x += w + gap
	}
}

// authOverlay is the trusted confirmation UI. The PIN never reaches the app:
// it goes from this overlay straight to the keystore, which signs exactly the
// prompt shown here.
type authOverlay struct {
	app    *App
	origin string
	prompt string
	// quotes: the lines of prompt (Line an index in its lines) that quote
	// an app's or the store's text, each drawn as quoteLines does.
	quotes  []FrameQuote
	pin     string
	err     string
	busy    bool
	submit  func(pin string)
	cancel  func()
	started time.Time
	// bio: a fingerprint confirms too (biometric.go), as bioAsk asks, with
	// bioStore saying what keeps the key; bioNote: why it no longer does.
	// bioWait: the sensor waits for a finger for it, the wait numbered
	// bioGen (an answer to an older one is dropped); bioListen starts the
	// next. done: answered, by the PIN or the finger.
	bio              bool
	bioAsk, bioStore string
	bioNote          string
	bioWait          bool
	bioGen           int
	bioListen        func()
	done             bool
}

const pinLen = 6

func (o *authOverlay) key(c *Core, k Key) {
	if o.busy || o.done {
		return
	}
	switch k.Name {
	case KeyEsc:
		c.popOverlay(o)
		o.cancel()
	case KeyBackspace:
		if o.pin != "" {
			o.pin = o.pin[:len(o.pin)-1]
		}
	case KeyEnter:
		if o.pin != "" {
			o.err = tr.T("Enter all %d digits of the payment PIN", pinLen)
		}
	case KeyRunes:
		for _, r := range c.fnRunes(k.Runes) {
			if unicode.IsDigit(r) && len(o.pin) < pinLen {
				o.pin += string(r)
			}
		}
		if len(o.pin) == pinLen {
			o.busy, o.err = true, ""
			pin := o.pin
			o.pin = ""
			o.submit(pin)
		}
	}
}

func (o *authOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bs := st(colFG, colTrustBG)
	can.Box(0, 1, W, H-1, st(colTrusted, colTrustBG), true)
	can.Text(2, 2, tr.T("■ System security check"), bold(st(colTrusted, colTrustBG)), W-4)
	var rows []bodyRow
	app, q := o.appLine()
	for _, l := range quoteLines(app, q, W-4) {
		rows = append(rows, bodyRow{2, W - 4, l, st(colDim, colTrustBG)})
	}
	if o.origin != "" {
		src, q := o.sourceLine()
		for _, l := range quoteLines(src, q, W-4) {
			rows = append(rows, bodyRow{2, W - 4, l, st(colWarn, colTrustBG)})
		}
	}
	rows = append(rows, bodyRow{})
	for i, line := range strings.Split(o.prompt, "\n") {
		wrapped := cv.Wrap(line, W-6)
		if q := slices.IndexFunc(o.quotes, func(q FrameQuote) bool { return q.Line == i }); q >= 0 {
			wrapped = quoteLines(line, o.quotes[q], W-6)
		}
		for _, l := range wrapped {
			rows = append(rows, bodyRow{3, W - 6, l, bold(bs)})
		}
	}
	if bl := o.bioLines(); len(bl) > 0 {
		rows = append(rows, bodyRow{})
		for _, line := range bl {
			for _, l := range cv.Wrap(line, W-6) {
				rows = append(rows, bodyRow{3, W - 6, l, st(colAccent, colTrustBG)})
			}
		}
	}
	// Under the body: a blank row, the PIN's, a blank row and the status's,
	// above the footer's.
	y := c.dialogBody(can, o, rows, 3, H-4-3-4)
	y++
	dots := strings.Repeat("● ", len(o.pin)) + strings.Repeat("○ ", pinLen-len(o.pin))
	can.Text(3, y, tr.T("Payment PIN  %s", dots), bs, W-6)
	y += 2
	if o.busy {
		can.Text(3, y, tr.T("Verifying…"), st(colAccent, colTrustBG), W-6)
	} else if o.err != "" {
		can.Text(3, y, o.err, bold(st(colDanger, colTrustBG)), W-6)
	}
	can.Text(3, H-4, tr.T("Digit keys to enter · Esc cancel"), st(colDim, colTrustBG), W-6)
	for i, l := range cv.Wrap(tr.T("The system draws this screen; apps cannot cover it or read what is typed. What is signed is what is shown above."), W-6) {
		if H-3+i < H-1 {
			can.Text(3, H-3+i, l, st(colDim, colTrustBG), W-6)
		}
	}
}

// appLine is the page's line naming the app that asks, the system's ID
// after its name, and its FrameQuote.
func (o *authOverlay) appLine() (string, FrameQuote) {
	return quoted(func(q func(string) string) string {
		return tr.T("App: %s (%s)", q(promptLine(o.app.M.Name, promptName)), o.app.M.ID)
	})
}

// sourceLine is the page's line naming the mini-program that asks (its
// origin, as its host gives it), and its FrameQuote.
func (o *authOverlay) sourceLine() (string, FrameQuote) {
	return quoted(func(q func(string) string) string {
		return tr.T("Source: %s (hosted by this app)", q(promptLine(originName(o.origin), maxOrigin)))
	})
}

// cutQuote is a line quoting an app's or the store's text on one line of w
// cells: where it is longer, what comes before its last keep characters ends
// in "…" and those stay (FrameQuote); where they leave no room, the line
// ends in "…".
func cutQuote(line string, keep, w int) string {
	if cv.StringWidth(line) <= w {
		return line
	}
	r := []rune(line)
	keep = min(max(keep, 0), len(r))
	head, tail := string(r[:len(r)-keep]), string(r[len(r)-keep:])
	if room := w - cv.StringWidth(tail); room > 2 {
		return cv.Truncate(head, room) + tail
	}
	return cv.Truncate(line, w)
}

// scanOverlay is the system scanner: the app receives the decoded text only,
// never camera frames.
type scanOverlay struct {
	app    *App
	origin string
	stream string
	cancel func()
	t0     time.Time
}

func (o *scanOverlay) key(c *Core, k Key) {
	if k.Name == KeyEsc {
		c.popOverlay(o)
		o.cancel()
	}
}

func (o *scanOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	can.Fill(0, 1, W, H-1, stBase)
	can.Fill(0, 1, W, 1, st(colFG, colTitle))
	can.Text(1, 1, tr.T("Scan · System camera"), bold(st(colTrusted, colTitle)), W-2)
	who, q := o.line()
	notes := viewfinderNotes(W, who, q, tr.T("The app gets only what is read, never the picture"))
	rows := max(1, H-5-len(notes))
	c.blitStream(can, 1, 2, W-2, rows, o.stream, false, tr.T("Opening the camera…"))
	line := 2 + int(time.Since(o.t0).Milliseconds()/120)%rows
	can.Restyle(4, line, W-8, func(s cv.Style) cv.Style { s.FG = colOK; return s })
	drawNotes(can, W, H, notes)
	softHint(can, tr.T("Esc cancel"))
}

// line is the line under the viewfinder naming the app the scan is for,
// and the page in it that asked; and its FrameQuote.
func (o *scanOverlay) line() (string, FrameQuote) {
	return quoted(func(q func(string) string) string {
		who := tr.T("“%s”", q(promptLine(o.app.M.Name, promptName)))
		if o.origin != "" {
			who = tr.T("“%s” (%s)", q(promptLine(originName(o.origin), maxOrigin)), q(promptLine(o.app.M.Name, promptName)))
		}
		return tr.T("Put the QR code in the frame · asked by %s", who)
	})
}

// A line under a viewfinder: what, and whether it is the system's own
// (dim) rather than the line naming the app.
type viewfinderNote struct {
	text string
	dim  bool
}

// viewfinderNotes are the lines under a viewfinder W cells wide: the line
// naming the app (quoting it as q says), then the system's, wrapped.
func viewfinderNotes(W int, who string, q FrameQuote, system string) []viewfinderNote {
	var notes []viewfinderNote
	for _, l := range quoteLines(who, q, W-2) {
		notes = append(notes, viewfinderNote{l, false})
	}
	for _, l := range cv.Wrap(system, W-2) {
		notes = append(notes, viewfinderNote{l, true})
	}
	return notes
}

// drawNotes draws a viewfinder's notes, the last on row H-4.
func drawNotes(can *cv.Canvas, W, H int, notes []viewfinderNote) {
	for i, n := range notes {
		sty := st(colFG, colBG)
		if n.dim {
			sty = st(colDim, colBG)
		}
		can.Text(1, H-3-len(notes)+i, n.text, sty, W-2)
	}
}

// incomingOverlay is the system incoming-call screen (CallKit-like): it works
// over any app, and the app is told only "answer", "decline" or, rung out
// unanswered, "missed".
type incomingOverlay struct {
	app *App
	n   ui.Notification
	at  time.Time
}

// voipRingMax: how long an app's call rings on the incoming-call screen;
// unanswered by then, it is a missed call. voipMissedNotif + "<app id>
// <call id>" is the system's notice of one. An app's calls ring
// voipRingsPerMinute times a minute at most (mayRing).
const (
	voipRingMax        = 60 * time.Second
	voipMissedNotif    = "voip-missed:"
	voipRingsPerMinute = 10
)

// mayRing: a's call n may ring. Past voipRingsPerMinute in the last minute
// it is missed at once instead, with no screen and no ringtone: else an
// app could ring again at each decline and keep the user from the rest of
// the phone. A person who calls again at each decline rings about every
// ten seconds. The app is told without a wake: it has just reported the
// call.
func (c *Core) mayRing(a *App, n ui.Notification) bool {
	now := c.now()
	kept := a.rings[:0]
	for _, t := range a.rings {
		if ago(now, t) < time.Minute {
			kept = append(kept, t)
		}
	}
	a.rings = kept
	if len(kept) < voipRingsPerMinute {
		a.rings = append(a.rings, now)
		return true
	}
	c.appLogf(a, "%s: its call %s not rung (%d rang in the last minute): missed", a.M.ID, capBytes(n.ID, 64), len(kept))
	c.missedCall(&incomingOverlay{app: a, n: n})
	c.deliver(a, ui.Msg{T: ui.MsgNotifAction, Value: n.ID, Action: "missed"})
	return false
}

func (o *incomingOverlay) key(c *Core, k Key) {
	switch k.Name {
	case KeyEnter:
		o.app.answered = true
		c.popOverlay(o)
		c.voipRingDone(o.app)
		c.setForeground(o.app)
		o.app.send(ui.Msg{T: ui.MsgNotifAction, Value: o.n.ID, Action: "answer"})
	case KeyEsc:
		c.popOverlay(o)
		c.voipRingDone(o.app)
		c.unanswered(o, "decline")
	}
}

// voipRingDone quiets a's ring once none of its calls rings: another call
// of a's still on its screen rings on, the user in a call of a's or not,
// as the dialer's waiting call rings during a call.
func (c *Core) voipRingDone(a *App) {
	if !c.voipRinging(a) {
		c.quiet("voip-ring:" + a.M.ID)
	}
}

// unanswered tells the app its call was declined or rung out, waking it
// for pushWakeBudget to tell its server: ringing, it was not frozen
// (voipRinging), and it is frozen again after.
func (c *Core) unanswered(o *incomingOverlay, action string) {
	a := o.app
	if !a.running || a.killed || a.ending {
		return
	}
	c.deliverBackground(a, ui.Msg{T: ui.MsgNotifAction, Value: o.n.ID, Action: action}, pushWakeBudget, true, "call "+o.n.ID+" "+action)
}

// ringOut takes down the incoming-call screens that rang voipRingMax
// unanswered, as missed calls.
func (c *Core) ringOut() {
	for _, o := range slices.Clone(c.overlays) {
		in, ok := o.(*incomingOverlay)
		if !ok || time.Since(in.at) < voipRingMax {
			continue
		}
		c.log.Printf("%s: its incoming call %s rang %s unanswered", in.app.M.ID, in.n.ID, voipRingMax)
		c.popOverlay(in)
		c.voipRingDone(in.app)
		c.unanswered(in, "missed")
		c.missedCall(in)
	}
}

// maxWithdrawLogged bounds the call IDs an app's run has an ignored
// withdrawal logged for.
const maxWithdrawLogged = 8

// withdrawCall takes down a's incoming-call screen for its call id
// (ui.MsgWithdrawCall): the caller hung up before it was answered. The
// screen and its ring go at once, and the call is missed as one rung out
// is; the app, which said so, is told nothing. Only a's own calls: an id
// with no call of a's ringing is ignored, logged once.
func (c *Core) withdrawCall(a *App, id string) {
	gone := false
	for _, o := range slices.Clone(c.overlays) {
		if in, ok := o.(*incomingOverlay); ok && in.app == a && in.n.ID == id {
			c.log.Printf("%s: its incoming call %s withdrawn: the caller hung up", a.M.ID, id)
			c.popOverlay(in)
			c.missedCall(in)
			gone = true
		}
	}
	if gone {
		c.voipRingDone(a)
		return
	}
	g := &a.guard
	if g.withdrawn == nil {
		g.withdrawn = map[string]bool{}
	}
	if g.withdrawn[id] || len(g.withdrawn) >= maxWithdrawLogged {
		return
	}
	g.withdrawn[id] = true
	c.log.Printf("%s: withdraw_call %q ignored: no call of its with that ID rings", a.M.ID, capBytes(id, 64))
}

// missedCall leaves the system's notice of a call that rang unanswered (rung
// out, withdrawn, or its app's process ended) or was not let ring
// (mayRing), naming the caller as the app's call did, and the app, which
// opening it opens. The notice counts as the app's (notif.of) and goes
// with it. A declined call leaves none, as the dialer's does not.
func (c *Core) missedCall(o *incomingOverlay) {
	c.putNotif(c.sys, ui.Notification{ID: voipMissedNotif + o.app.M.ID + " " + o.n.ID,
		Title: tr.T("Missed call: %s (%s)", o.n.Title, o.app.M.Name)}, "", o.app)
}

// missedCallApp: n is the system's notice of a missed call (ok), and the app
// it opens.
func (c *Core) missedCallApp(n *notif) (*App, bool) {
	if n.about == nil || !strings.HasPrefix(n.n.ID, voipMissedNotif) {
		return nil, false
	}
	return n.about, true
}

// incomingGone takes down the incoming-call screens of an app whose
// process ended, and their ring, as missed calls: the call was that
// process's, and answered it would bring to the front an app with no
// process that nothing starts.
func (c *Core) incomingGone(a *App) {
	gone := false
	for _, o := range slices.Clone(c.overlays) {
		if in, ok := o.(*incomingOverlay); ok && in.app == a {
			c.log.Printf("%s: its incoming call %s ends with it", a.M.ID, in.n.ID)
			c.popOverlay(in)
			c.missedCall(in)
			gone = true
		}
	}
	if gone {
		c.quiet("voip-ring:" + a.M.ID)
	}
}

func (o *incomingOverlay) render(c *Core, can *cv.Canvas) {
	W, H := c.cfg.W, c.cfg.H
	bg := cv.RGB{16, 40, 30}
	can.Fill(0, 1, W, H-1, st(colFG, bg))
	center := func(y int, s string, sty cv.Style) {
		can.Text((W-cv.StringWidth(s))/2, y, s, sty, W)
	}
	kind := tr.T("Video call invitation")
	if o.n.Body != "" {
		kind = o.n.Body
	}
	center(4, kind, st(colDim, bg))
	center(7, o.n.Title, bold(st(colFG, bg)))
	center(9, tr.T("From “%s”", o.app.M.Name), st(colDim, bg))
	dots := []string{"●  ○  ○", "○  ●  ○", "○  ○  ●"}
	center(12, dots[int(time.Since(o.at).Milliseconds()/500)%3], st(colOK, bg))
	center(H-4, tr.T("Enter answer        Esc decline"), bold(st(colFG, bg)))
	can.Text(2, H-3, "●", st(colOK, bg), 1)
	can.Text(W-3, H-3, "●", st(colDanger, bg), 1)
}
