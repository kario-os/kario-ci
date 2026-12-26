package shell

import (
	"strings"
)

// What each system overlay shows, for the pixel renderer (see frame.go). The
// wording matches the text renderer's.

func (m *menuOverlay) frame(c *Core) *FrameOverlay {
	o := &FrameOverlay{Kind: "menu", Title: m.title}
	if m.palette {
		q := m.query
		o.Query = &q
	}
	last, keys := "", c.phoneKeys()
	for i, e := range m.visible() {
		if e.group != last {
			o.Items = append(o.Items, FrameMenuItem{Header: true, Text: e.group})
			last = e.group
		}
		o.Items = append(o.Items, FrameMenuItem{Text: e.label, Key: frameKey(keys, e.key), Sel: i == m.sel})
	}
	if len(o.Items) == 0 {
		o.Lines = []string{tr.T("(No match)")}
	}
	if v := c.current().top(); m.anchor != "" && v != nil {
		if at := frameOrigin(v, m.anchor); at != nil && at.Tile == nil {
			o.Anchor = &at.Node
		}
	}
	return o
}

// nineKeyPad is the 9-key pad's keys by keys.toml's names, as an
// emulator's sku.json lists them (tools/sku.py: NEEDED and the t9 form's).
var nineKeyPad = []string{"soft-left", "soft-right", "ok", "back", "clear", "call", "end", "up", "down", "left", "right",
	"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "star", "pound"}

// phoneKeys are the keys the phone has, by keyID: its own keypad's
// (sku.json's factory keys) with what its Fn layer types, else the 9-key
// pad's while it types on one. Nil where they are not known: a computer's
// keyboard, or a whole phone's Bluetooth or USB one, has what a menu names.
func (c *Core) phoneKeys() map[string]bool {
	has := map[string]bool{}
	switch {
	case c.cfg.SKU.Factory.Keypad != nil:
		for _, n := range c.cfg.SKU.Factory.Keys {
			has[keyID(factoryKeyFor(n))] = true
		}
		for _, r := range c.cfg.SKU.Fn {
			has[r] = true
		}
	case c.nineKeys():
		for _, n := range nineKeyPad {
			has[keyID(factoryKeyFor(n))] = true
		}
	default:
		return nil
	}
	return has
}

// frameKey is how the pixel frame shows a menu entry's key (keyLabel's):
// named as the phone names it, "" where the phone (has: phoneKeys) has no
// such key. Without has it stays the text renderer's.
func frameKey(has map[string]bool, label string) string {
	if has == nil || label == "" {
		return label
	}
	switch k := labelKey(label); {
	case !has[k]:
		return ""
	case k == KeyF4:
		return tr.T("Red key")
	case k == KeyCall:
		return tr.T("Call key")
	}
	return label
}

// labelKey is the key, by keyID, that a menu entry's label names.
func labelKey(label string) string {
	switch label {
	case "F3":
		return KeyF3
	case "F4":
		return KeyF4
	case "←":
		return KeyLeft
	case "→":
		return KeyRight
	case tr.T("Call key"):
		return KeyCall
	case tr.T("Hold OK"):
		return KeyEnter
	}
	if len([]rune(label)) == 1 {
		return keyID(Runes(label))
	}
	return label
}

// keyID names a key the Shell gets: a character by itself, a letter in
// lower case (with Shift it is the same key), any other key by its name.
func keyID(k Key) string {
	if k.Name == KeyRunes {
		return strings.ToLower(string(k.Runes))
	}
	return k.Name
}

func (o *confirmOverlay) frame(c *Core) *FrameOverlay {
	yes, no := o.labels()
	return &FrameOverlay{Kind: "confirm", Lines: strings.Split(o.text, "\n"), Choices: []string{yes, no}}
}

func (o *permOverlay) frame(c *Core) *FrameOverlay {
	f := &FrameOverlay{Kind: "perm", Title: tr.T("System permission"), Note: o.note()}
	f.Choices, f.Choice = o.choices()
	who, q := o.whoLine()
	f.Lines, f.Quotes = []string{who}, []FrameQuote{q}
	if o.origin != "" {
		grant, q := o.grantLine()
		q.Line = 1
		f.Lines = append(f.Lines, grant)
		f.Quotes = append(f.Quotes, q)
	}
	for _, p := range o.perms {
		if o.always {
			// The renderers wrap lines, not items: the purpose shows whole.
			f.Lines = append(f.Lines, "· "+o.label(p))
			continue
		}
		f.Items = append(f.Items, FrameMenuItem{Text: o.label(p)})
	}
	return f
}

func (o *authOverlay) frame(c *Core) *FrameOverlay {
	app, aq := o.appLine()
	f := &FrameOverlay{Kind: "auth", Title: tr.T("System security check"), PIN: [2]int{len(o.pin), pinLen},
		Lines: append([]string{app}, strings.Split(o.prompt, "\n")...), Quotes: []FrameQuote{aq},
		Footer: []string{tr.T("Digit keys to enter · Back cancel"),
			tr.T("The system draws this screen; apps cannot cover it or read what is typed. What is signed is what is shown above.")}}
	for _, q := range o.quotes {
		f.Quotes = append(f.Quotes, FrameQuote{Line: 1 + q.Line, Keep: q.Keep, Spans: q.Spans})
	}
	if o.origin != "" {
		var sq FrameQuote
		f.Warn, sq = o.sourceLine()
		f.WarnKeep, f.WarnSpans = &sq.Keep, sq.Spans
	}
	f.Lines = append(f.Lines, o.bioLines()...)
	switch {
	case o.busy:
		f.Note = tr.T("Verifying…")
	case o.err != "":
		f.Note, f.NoteBad = o.err, true
	}
	return f
}

func (o *scanOverlay) frame(c *Core) *FrameOverlay {
	who, q := o.line()
	f := &FrameOverlay{Kind: "scan", Title: tr.T("Scan · System camera"),
		Lines: []string{who}, Quotes: []FrameQuote{q},
		Footer: []string{tr.T("The app gets only what is read, never the picture"), tr.T("Back cancel")},
		Image:  c.frameStream(o.stream, mediaW, mediaW, false)}
	f.Phase, f.Period = c.overlayPhase(o.t0, scanCycle)
	return f
}

func (o *incomingOverlay) frame(c *Core) *FrameOverlay {
	kind := tr.T("Video call invitation")
	if o.n.Body != "" {
		kind = o.n.Body
	}
	phase, period := c.overlayPhase(o.at, ringCycle)
	return &FrameOverlay{Kind: "incoming", Title: o.n.Title, Lines: []string{kind, tr.T("From “%s”", o.app.M.Name)},
		Choices: []string{tr.T("Answer"), tr.T("Decline")}, Phase: phase, Period: period,
		Footer: []string{tr.T("OK answer · Back decline")}}
}
