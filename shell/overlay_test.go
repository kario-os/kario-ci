package shell

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/ui"
)

func TestPaletteMatchesUntruncated(t *testing.T) {
	m := &menuOverlay{palette: true, entries: []menuEntry{
		{group: "Go to", label: "Mini program “Morning Coffee Or…", find: "Mini program “Morning Coffee Order” · Camera"},
		{group: "Apps", label: "Settings"},
	}}
	for _, q := range []string{"Morning", "Morning Coffee Order", "camera", "Settings"} {
		m.query = q
		if len(m.visible()) != 1 {
			t.Errorf("query %q: %d matches, want 1", q, len(m.visible()))
		}
	}
	m.query = "no such entry"
	if len(m.visible()) != 0 {
		t.Errorf("query %q matched", m.query)
	}
}

func TestPaletteExactNameFirst(t *testing.T) {
	// The idle screen lists SMS notifications before the apps.
	m := &menuOverlay{palette: true, entries: []menuEntry{
		{group: "Go to", label: "Messages: Wang", find: "Messages: Wang"},
		{group: "Go to", label: "Messages: Carrier", find: "Messages: Carrier"},
		{group: "Apps", label: "Messages"},
	}}
	m.query = "messages"
	got := m.visible()
	if len(got) != 3 || got[0].label != "Messages" || got[1].label != "Messages: Wang" || got[2].label != "Messages: Carrier" {
		t.Errorf("query %q: %v, want the app first and the rest in order", m.query, got)
	}
}

func TestPaletteCommandsOnSearch(t *testing.T) {
	m := &menuOverlay{palette: true, entries: []menuEntry{
		{group: "Apps", label: "Settings"},
		{group: "Commands", label: "Settings · Bluetooth", search: true},
	}}
	if got := m.visible(); len(got) != 1 || got[0].label != "Settings" {
		t.Errorf("empty query: %v, want the app only", got)
	}
	m.query = "bluetooth"
	if got := m.visible(); len(got) != 1 || got[0].label != "Settings · Bluetooth" {
		t.Errorf("query %q: %v, want the command", m.query, got)
	}
}

// The palette's Go to finds its row by ID when it runs: an update of the
// page while the palette is open (a page that refreshes itself, as
// Settings › VPN does every 2 s) keeps the jump; a row the update took
// away is not jumped to, and the focus stays where it was.
func TestPaletteGoToAcrossAnUpdate(t *testing.T) {
	c := loopCore(t, t.TempDir())
	page := func(ids ...string) ui.Screen {
		s := ui.Screen{ID: "vpnapps", Title: "Apps through the VPN"}
		for _, id := range ids {
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: id, Title: "Row " + id, Actions: []ui.Action{{ID: "choose", Label: "Use", Primary: true}}})
		}
		return s
	}
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		for _, tc := range []struct {
			update ui.Screen
			want   string
		}{
			{page("all", "except", "store"), "store"},
			{page("all", "except"), "except"},
		} {
			v := newView(page("all", "except", "store"))
			v.focus, v.focusIdx = "except", 1
			a := &App{M: &Manifest{ID: "com.example.settings", Name: "Example"}, running: true, ready: true,
				started: time.Now().Add(-time.Minute), stack: []*View{v}}
			c.fg = a
			c.key(Runes("/"))
			for _, r := range "Row store" {
				c.key(Runes(string(r)))
			}
			c.appMsg(a, ui.Msg{T: ui.MsgUpdate, Screen: &tc.update})
			c.key(Named(KeyEnter))
			if len(c.overlays) != 0 || v.focus != tc.want {
				t.Errorf("an update to %d rows before OK: %d overlays, focus on %q, want %q", len(tc.update.Body), len(c.overlays), v.focus, tc.want)
			}
			c.fg = nil
		}
		return nil
	})
}

// A choice row tapped opens its values in a menu the system draws under
// the row's title: an app's row titled as the system's dialogs are has the
// app's name in front, as the app's screens have (reservedTitle), on the
// screen and in the frame; another title, and the system's own row, show
// as they are.
func TestChoicesTitleOfAnAppMarked(t *testing.T) {
	c := textCore(t)
	reserved := tr.T("System security check")
	choices := func(a *App, title string) string {
		t.Helper()
		row := ui.Node{Kind: ui.KindItem, ID: "level", Title: title, Actions: []ui.Action{{ID: "on", Label: "On", Checked: true}, {ID: "off", Label: "Off"}}}
		v := newView(ui.Screen{ID: "main", Title: "Main", Body: []ui.Node{row}})
		if !c.openChoices(a, v, &v.S.Body[0]) {
			t.Fatalf("%q tapped: no menu", title)
		}
		m, _ := overlayOf[*menuOverlay](c)
		defer c.popOverlay(m)
		if f := m.frame(c); f.Title != m.title || !strings.Contains(c.Render().Plain(), " "+m.title+" ") {
			t.Errorf("the menu titled %q: the frame's title %q, the screen:\n%s", m.title, f.Title, c.Render().Plain())
		}
		return m.title
	}
	a := c.appByID("com.test.a")
	if got, want := choices(a, reserved), tr.T("%s: %s", a.M.Name, reserved); got != want {
		t.Errorf("an app's row titled %q opens a menu titled %q, want %q", reserved, got, want)
	}
	if got := choices(a, "Turn on at"); got != "Turn on at" {
		t.Errorf("an app's row titled %q opens a menu titled %q", "Turn on at", got)
	}
	if got := choices(c.sys, reserved); got != reserved {
		t.Errorf("the system's row titled %q opens a menu titled %q", reserved, got)
	}
}

// The Options menu the system draws heads the focused row's actions with
// the row's name: an app's row named as the system's dialogs are has the
// app's name in front (reservedTitle), on the screen and in the frame, so
// it cannot pass for a group of the system's own; another name, and the
// system's own row, show as they are.
func TestOptionsGroupOfAnAppMarked(t *testing.T) {
	c := textCore(t)
	reserved := tr.T("System security check")
	group := func(a *App, title string) string {
		t.Helper()
		row := ui.Node{Kind: ui.KindItem, ID: "check", Title: title, Actions: []ui.Action{{ID: "run", Label: "Run"}}}
		v := newView(ui.Screen{ID: "main", Title: "Main", Body: []ui.Node{row}})
		c.openMenu(a, v, false)
		m, ok := overlayOf[*menuOverlay](c)
		if !ok {
			t.Fatalf("%q: no menu", title)
		}
		defer c.popOverlay(m)
		i := slices.IndexFunc(m.entries, func(e menuEntry) bool { return e.label == "Run" })
		if i < 0 {
			t.Fatalf("%q: no Run in %+v", title, m.entries)
		}
		g := m.entries[i].group
		if f := m.frame(c); !slices.Contains(f.Items, FrameMenuItem{Header: true, Text: g}) || !strings.Contains(c.Render().Plain(), g) {
			t.Errorf("the group %q: the frame's items %+v, the screen:\n%s", g, f.Items, c.Render().Plain())
		}
		return g
	}
	a := c.appByID("com.test.a")
	if got, want := group(a, reserved), cv.Truncate(tr.T("%s: %s", a.M.Name, reserved), 16); got != want {
		t.Errorf("an app's row named %q heads the Options menu's group %q, want %q", reserved, got, want)
	}
	if got := group(a, "Turn on at"); got != "Turn on at" {
		t.Errorf("an app's row named %q heads the group %q", "Turn on at", got)
	}
	if got, want := group(c.sys, reserved), cv.Truncate(reserved, 16); got != want {
		t.Errorf("the system's row named %q heads the group %q, want %q", reserved, got, want)
	}
}

// nospace is s without its spaces, as text wrapped over rows reads.
func nospace(s string) string { return strings.Join(strings.Fields(s), "") }

// quotedRows are the rows of screen (trimmed of a box's edges) from the
// first starting with first to the one where, read without spaces, they
// end with end.
func quotedRows(screen, first, end string) []string {
	var rows []string
	for _, row := range strings.Split(screen, "\n") {
		row = strings.Trim(row, "║ ")
		if len(rows) == 0 && !strings.HasPrefix(row, first) {
			continue
		}
		rows = append(rows, row)
		if strings.HasSuffix(nospace(strings.Join(rows, "")), nospace(end)) {
			return rows
		}
	}
	return nil
}

// checkQuoted checks a line quoting text, label before it and end after
// it, drawn on the text renderer's screen: from label to end on rows,
// none starting inside text (none starts with its first character), text
// cut in its middle where it does not fit, its last characters kept.
func checkQuoted(t *testing.T, screen, label, text, end string, cut bool) {
	t.Helper()
	first := label
	if f := strings.Fields(label); len(f) > 0 {
		first = f[0]
	}
	rows := quotedRows(screen, first, end)
	r := []rune(text)
	joined := nospace(strings.Join(rows, ""))
	if len(rows) == 0 || !strings.HasPrefix(joined, nospace(label)) || !strings.HasSuffix(joined, nospace(string(r[len(r)-4:])+end)) ||
		strings.Contains(joined, "…") != cut || cut != !strings.Contains(joined, nospace(text)) {
		t.Errorf("the line %q quoting %q drawn as %q, want it whole, %q kept, cut: %v:\n%s", label+text+end, text, rows, string(r[len(r)-4:])+end, cut, screen)
	}
	for _, row := range strings.Split(screen, "\n") {
		if row = strings.Trim(row, "║ "); strings.HasPrefix(row, string(r[0])) {
			t.Errorf("a row starts inside the quoted %q: %q:\n%s", text, row, screen)
		}
	}
}

// A mini-program's PIN page names it on lines of their own, its origin as
// its host gives it: an origin too long for a line is cut in its middle,
// its end kept, and the line wraps before the system's end, never inside
// the origin; the frame tells the pixel renderers where the origin is
// (warn_spans) and what to keep where they draw it on one line
// (warn_keep). A line separator in it is a space.
func TestMiniProgramSourceWrapsBeforeTheSystemsWords(t *testing.T) {
	c := textCore(t)
	label, end, _ := strings.Cut(tr.T("Source: %s (hosted by this app)", "\x00"), "\x00")
	origin := strings.Repeat("\u5bbd", 20) + "\u2028" + strings.Repeat("\u5bbd", 20)
	c.pushOverlay(&authOverlay{app: c.appByID("com.test.a"), origin: origin, prompt: "Pay 36.00", started: time.Now(),
		cancel: func() {}, submit: func(string) {}})
	shown := strings.ReplaceAll(origin, "\u2028", " ")
	checkQuoted(t, c.Render().Plain(), label, shown, end, true)
	o, _ := overlayOf[*authOverlay](c)
	f := o.frame(c)
	at := utf8.RuneCountInString(label)
	if r := []rune(f.Warn); f.WarnKeep == nil || *f.WarnKeep > len(r) || string(r[len(r)-*f.WarnKeep:]) != end || strings.ContainsRune(f.Warn, '\u2028') ||
		!slices.Equal(f.WarnSpans, [][2]int{{at, at + utf8.RuneCountInString(shown)}}) {
		t.Errorf("the frame's warning %q, keeping %v, spans %v, want it to keep %q and quote %q", f.Warn, f.WarnKeep, f.WarnSpans, end, shown)
	}
}

// A permission dialog names who asks: a mini-program by its origin as its
// host gives it, an app by its name. Too long for a line, the line wraps
// before the system's words, never inside the quoted text, which is cut
// in its middle, its end kept, where it does not fit on a line; an origin
// claiming to be the system's next line does not start a row. The frame
// tells the pixel renderers where the quoted texts are (spans) and what
// to keep where they draw it on one line (keep). A line separator in the
// origin is a space.
func TestPermissionAskerWrapsBeforeTheSystemsWords(t *testing.T) {
	c := textCore(t)
	host := c.appByID("com.test.a")
	wide := strings.Repeat("\u5bbd", 20)
	grant := tr.T("Asks to use (granted to “%s”):", host.M.Name)
	for _, tc := range []struct {
		app    *App
		origin string
		line   string
		quoted string
		names  []string
	}{
		{host, wide + "\u2028" + grant, tr.T("In “%s”: “%s”", host.M.Name, "\x00"), wide + " " + grant, []string{host.M.Name, wide + " " + grant}},
		{&App{M: &Manifest{ID: "com.test.long", Name: wide}}, "", tr.T("“%s” asks to use:", "\x00"), wide, []string{wide}},
	} {
		label, end, _ := strings.Cut(tc.line, "\x00")
		o := &permOverlay{app: tc.app, origin: tc.origin, perms: []string{ui.PermCamera}, yes: true, decide: func(bool) {}}
		can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
		o.render(c, can)
		screen := can.Plain()
		checkQuoted(t, screen, label, tc.quoted, end, true)
		n := 0
		for _, row := range strings.Split(screen, "\n") {
			if strings.HasPrefix(strings.Trim(row, "║ "), grant) {
				n++
			}
		}
		if tc.origin != "" && n != 1 {
			t.Errorf("origin %q: %d rows start %q, want the system's one:\n%s", tc.origin, n, grant, screen)
		}
		f := o.frame(c)
		r := []rune(f.Lines[0])
		q := f.Quotes[slices.IndexFunc(f.Quotes, func(q FrameQuote) bool { return q.Line == 0 })]
		var names []string
		for _, s := range q.Spans {
			names = append(names, string(r[s[0]:s[1]]))
		}
		if q.Keep > len(r) || string(r[len(r)-q.Keep:]) != end || strings.ContainsRune(f.Lines[0], '\u2028') || !slices.Equal(names, tc.names) {
			t.Errorf("origin %q: the frame's lines %q, quotes %+v (quoting %q), want line 0 to keep %q and quote %q", tc.origin, f.Lines, f.Quotes, names, end, tc.names)
		}
	}
}

// The security check's line naming the app wraps before the app's ID,
// which stays whole, as does a name that fits on a line: before, the name
// was cut short to keep the line on one row.
func TestSecurityCheckAppLineWrapsWhole(t *testing.T) {
	c := textCore(t)
	name := "Morning Coffee Ordering"
	app := &App{M: &Manifest{ID: "com.test.long", Name: name}}
	o := &authOverlay{app: app, prompt: "Pay 36.00", started: time.Now(), cancel: func() {}, submit: func(string) {}}
	can := cv.New(c.cfg.W, c.cfg.H, cv.Style{})
	o.render(c, can)
	label, end, _ := strings.Cut(tr.T("App: %s (%s)", "\x00", app.M.ID), "\x00")
	checkQuoted(t, can.Plain(), label, name, end, false)
	line, q := o.appLine()
	if want := (FrameQuote{Keep: utf8.RuneCountInString(end), Spans: [][2]int{{utf8.RuneCountInString(label), utf8.RuneCountInString(label + name)}}}); !reflect.DeepEqual(q, want) {
		t.Errorf("the app line %q quotes %+v, want %+v", line, q, want)
	}
	if f := o.frame(c); !reflect.DeepEqual(f.Quotes[0], q) {
		t.Errorf("the frame quotes %+v, want %+v first", f.Quotes, q)
	}
}

// The viewfinders' lines are read whole in the text renderer: the line
// naming the app (and the page that asked) wraps before the system's
// words, never inside a name; the system's line wraps rather than ending
// at the screen's edge. The frame tells the pixel renderers where the
// names are, and puts the system's line in the footer, which they wrap.
func TestViewfinderLinesWrapWhole(t *testing.T) {
	c := textCore(t)
	app := &App{M: &Manifest{ID: "com.test.long", Name: "Morning Coffee Ordering"}}
	scan := &scanOverlay{app: app, origin: "Coffee", t0: time.Now(), cancel: func() {}}
	capture := &captureOverlay{app: app, shoot: func() {}, cancel: func() {}}
	dev, _ := DeviceByID("bar-t9")
	for _, tc := range []struct {
		o      overlay
		line   func() (string, FrameQuote)
		system string
		names  []string
	}{
		{scan, scan.line, tr.T("The app gets only what is read, never the picture"), []string{"Coffee", app.M.Name}},
		{capture, capture.line, tr.T("The photo goes into the system's Pictures; the app gets only this one"), []string{app.M.Name}},
	} {
		c.overlays = []overlay{tc.o}
		screen := c.Render().Plain()
		line, q := tc.line()
		r := []rune(line)
		last := q.Spans[len(q.Spans)-1]
		checkQuoted(t, screen, string(r[:last[0]]), string(r[last[0]:last[1]]), string(r[last[1]:]), false)
		if !strings.Contains(nospace(screen), nospace(tc.system)) {
			t.Errorf("the system's line %q not whole:\n%s", tc.system, screen)
		}
		var names []string
		for _, s := range q.Spans {
			names = append(names, string(r[s[0]:s[1]]))
		}
		f := c.Frame(dev).Overlay
		if f == nil {
			t.Fatalf("%T: the frame has no overlay", tc.o)
		}
		if !slices.Equal(names, tc.names) || !slices.Equal(f.Lines, []string{line}) || len(f.Quotes) != 1 || !reflect.DeepEqual(f.Quotes[0], q) || len(f.Footer) == 0 || f.Footer[0] != tc.system {
			t.Errorf("%T: the line %q quoting %q, the frame's lines %q, quotes %+v, footer %q", tc.o, line, names, f.Lines, f.Quotes, f.Footer)
		}
	}
}

// quoted marks where in its line each text it quotes is and keeps what
// comes after the last; an empty text marks nothing.
func TestQuotedMarksEachText(t *testing.T) {
	line, q := quoted(func(q func(string) string) string {
		return "In \u201c" + q("A") + "\u201d: \u201c" + q("\u5bbd\u5bbd") + "\u201d" + q("") + "!"
	})
	if want := (FrameQuote{Keep: 1, Spans: [][2]int{{4, 5}, {9, 11}}}); line != "In \u201cA\u201d: \u201c\u5bbd\u5bbd\u201d!" || !reflect.DeepEqual(q, want) {
		t.Errorf("quoted: %q, %+v, want %+v", line, q, want)
	}
}

// A row that wraps (the notification center's, the pay sample's bills)
// shows its title and subtitle whole in the text renderer, at most 3 and
// 6 lines of them; one that does not is cut as before.
func TestWrappingItemShowsItsTextWhole(t *testing.T) {
	c := textCore(t)
	body := tr.T("A problem report is kept on the phone, nothing is sent. Save it to Files (a computer you trust gets it over USB) or share it.")
	n := ui.Node{Kind: ui.KindItem, Icon: "R", Title: "Settings · Settings stopped responding", Subtitle: body, Trailing: "12:00"}
	plain := c.drawItem(&n, c.cfg.W, false).Plain()
	n.Wrap = true
	b := c.drawItem(&n, c.cfg.W, false)
	text := strings.Replace(nospace(b.Plain()), n.Trailing, "", 1)
	if !strings.Contains(text, nospace(n.Title)) || !strings.Contains(text, nospace(body)) || strings.Contains(text, "…") || b.H < 4 {
		t.Errorf("a wrapping row drawn as:\n%s", b.Plain())
	}
	if strings.Contains(nospace(plain), nospace(body)) {
		t.Errorf("a row that does not wrap shows all of a long subtitle:\n%s", plain)
	}
	n.Subtitle = strings.Repeat(body+" ", 10)
	if b := c.drawItem(&n, c.cfg.W, false); b.H > itemTitleLines+itemSubLines || !strings.Contains(b.Plain(), "…") {
		t.Errorf("a wrapping row of a long text drawn %d rows high:\n%s", b.H, b.Plain())
	}
	c.notifs = []*notif{{app: c.sys, n: ui.Notification{Title: "Settings stopped responding", Body: body}, at: time.Now()}}
	for _, node := range c.systemScreen("sys.notifs").Body {
		if strings.HasPrefix(node.ID, "n:") && !node.Wrap {
			t.Errorf("the notification center's row %+v does not wrap", node)
		}
	}
}

// The pixel frame's Options menu names only the keys the phone has, as the
// phone names them: on a 9-key phone the SMS thread's letters and Switch
// apps' F3 go and the end key is the red key; a keyboard phone keeps its
// letters. Without a keypad of the phone's own (the developer machine, a
// whole phone's Bluetooth keyboard) they are the text renderer's, but on
// the 9-key pad (a selftest's keypad t9). A board with an F3 key keeps it.
// The text renderer keeps a computer keyboard's names throughout.
func TestMenuFrameNamesThePhonesKeys(t *testing.T) {
	thread := ui.Screen{ID: "thread", Title: "13800000002", Focus: "text", Body: []ui.Node{{Kind: ui.KindInput, ID: "text"}},
		Actions: []ui.Action{{ID: ui.ActionCall, Label: "Call", Key: "l"}, {ID: "attach", Label: "Attach a picture", Key: "p"},
			{ID: "later", Label: "Send later", Key: "t"}, {ID: "delete-thread", Label: "Delete conversation"}}}
	// The red key's name, translated once the Shell has put its language in
	// force (New), as the menu's words are.
	const red = "Red key"
	for _, tc := range []struct {
		name, sku, pad string
		f3, letters    bool
		standby, tasks string
	}{
		{"the 9-key reference phone", "ref-t9-qcm6490-4g", "t9", false, false, red, ""},
		{"the 9-key emulator", "qemu-t9", "t9", false, false, red, ""},
		{"the 9-key emulator typing on its keyboard", "qemu-t9", "qwerty", false, false, red, ""},
		{"the keyboard reference phone", "ref-qwerty-qcm6490-4g", "qwerty", false, true, red, ""},
		{"a 9-key board with an F3 key", "ref-t9-qcm6490-4g", "t9", true, false, red, "F3"},
		{"the 9-key pad on the developer machine", "", "t9", false, false, red, ""},
		{"a keyboard on the developer machine", "", "qwerty", false, true, "F4", "F3"},
		{"a whole phone's keyboard", "oneplus-fajita-t9", "qwerty", false, true, "F4", "F3"},
		{"a whole phone on the 9-key pad", "oneplus-fajita-t9", "t9", false, false, red, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := textCore(t)
			standby, tasks, standbyKey := tr.T("Back to the standby screen"), tr.T("Switch apps"), tc.standby
			if standbyKey == red {
				standbyKey = tr.T("Red key")
			}
			if tc.sku != "" {
				raw, err := os.ReadFile(filepath.Join("..", "factory", "testdata", tc.sku+".json"))
				if err != nil {
					t.Fatal(err)
				}
				if tc.f3 {
					raw = bytes.Replace(raw, []byte(`"keys": [`), []byte(`"keys": ["f3", `), 1)
				}
				path := filepath.Join(t.TempDir(), "sku.json")
				if err := os.WriteFile(path, raw, 0o644); err != nil {
					t.Fatal(err)
				}
				if c.cfg.SKU, err = LoadSKUFile(path); err != nil {
					t.Fatal(err)
				}
			}
			c.SetKeypad(tc.pad)
			a := &App{M: &Manifest{ID: "com.test.sms", Name: "Messages"}, running: true, ready: true, out: make(chan outbound, 64)}
			v := newView(thread)
			a.stack = []*View{v}
			c.apps, c.fg = append(c.apps, a), a
			c.openMenu(a, v, false)
			m, ok := overlayOf[*menuOverlay](c)
			if !ok {
				t.Fatal("no Options menu")
			}
			items := m.frame(c).Items
			got := map[string]string{}
			for _, it := range items {
				if r := []rune(it.Key); len(r) == 1 && unicode.IsLetter(r[0]) && !tc.letters {
					t.Errorf("%q has the key %q, which the phone does not have", it.Text, it.Key)
				}
				got[it.Text] = it.Key
			}
			want := map[string]string{standby: standbyKey, tasks: tc.tasks, "Call": "", "Attach a picture": "", "Send later": ""}
			if tc.letters {
				want["Call"], want["Attach a picture"], want["Send later"] = "l", "p", "t"
			}
			for text, key := range want {
				if k, ok := got[text]; !ok || k != key {
					t.Errorf("the frame's %q has the key %q, want %q (the items %+v)", text, k, key, items)
				}
			}
			if screen := c.Render().Plain(); !strings.Contains(screen, "F4") {
				t.Errorf("the text renderer's menu does not name F4:\n%s", screen)
			}
		})
	}
}
