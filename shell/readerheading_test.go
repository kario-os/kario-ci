package shell

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// headingsCore is a Core with the screen reader on and a page of groups in
// front, the focus on focus: rows above the first heading, under a section
// without the heading role (as Go apps' literal sections are), under one
// with it (sdk.Section's, KarioUI's), after a rule, under a text with the
// role, and under a row with it that takes the focus.
func headingsCore(t *testing.T, focus string) (*Core, *View) {
	more := headingRow("more", "More settings")
	more.Role = ui.RoleHeading
	row := headingRow
	return readerOnPage(t, ui.Screen{ID: "groups", Title: "Settings", Body: []ui.Node{
		row("search", "Search"),
		{Kind: ui.KindSection, Text: "Network"},
		row("wifi", "Wi-Fi"),
		row("bt", "Bluetooth"),
		{Kind: ui.KindSection, Text: "Display", Role: ui.RoleHeading},
		row("bright", "Brightness"),
		{Kind: ui.KindText, Style: ui.StyleDim, Text: "Dims at night"},
		row("theme", "Theme"),
		{Kind: ui.KindSection},
		row("about", "About phone"),
		{Kind: ui.KindText, Text: "Sound", Role: ui.RoleHeading},
		row("ring", "Ringtone"),
		more,
		row("reset", "Reset"),
	}}, focus)
}

// headingRow is a row of a page of groups.
func headingRow(id, title string) ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: id, Title: title, Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}}
}

// readerOnPage is a Core with the screen reader on and the page s in
// front, the focus on focus.
func readerOnPage(t *testing.T, s ui.Screen, focus string) (*Core, *View) {
	c := loopCore(t, t.TempDir())
	v := newView(s)
	v.focus = focus
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.Render()
		if err := c.settingsSet(ui.SettingScreenReader, 1); err != nil {
			return err
		}
		c.Render()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return c, v
}

// spokenAs is a line of the reader's: its parts with the language's pause.
func spokenAs(parts ...string) string {
	out := parts[0]
	for _, p := range parts[1:] {
		out = tr.T("%s, %s", out, p)
	}
	return out
}

// steps moves the focus by each of dirs in turn and checks the one line
// the reader says after each.
func steps(c *Core, v *View, dirs []int, want []string) error {
	for i, dir := range dirs {
		_, n := c.spokenSince(0)
		c.moveFocus(v, dir)
		c.Render()
		if got := said(c, n); len(got) != 1 || got[0] != want[i] {
			return fmt.Errorf("step %d (%+d): said %q, want %q", i+1, dir, got, want[i])
		}
	}
	return nil
}

// As the focus goes into another group the reader says the group's
// heading, then the row, as TalkBack says a list's group header: a section
// with words, with the heading role or without, or a text with the role;
// within a group only the row. A row with the heading role that takes the
// focus is said as itself, not twice, and its rows after it without it.
// Before 2026-12-25 it said only the rows.
func TestScreenReaderSaysTheGroupsHeading(t *testing.T) {
	c, v := headingsCore(t, "search")
	place := func(i int) string { return tr.T("item %d of %d", i, 9) }
	if err := c.onLoop(func() error {
		if got, want := said(c, 1), spokenAs("Settings", "Search", place(1)); strings.Join(got, "|") != want {
			return fmt.Errorf("turned on above the first heading: %q, want %q", got, want)
		}
		return steps(c, v, []int{1, 1, 1, 1, 1, 1, 1, 1, -1, -1, -1, -1, -1, -1}, []string{
			spokenAs("Network", "Wi-Fi", place(2)),
			spokenAs("Bluetooth", place(3)),
			spokenAs("Display", "Brightness", place(4)),
			spokenAs("Theme", place(5)),
			spokenAs("About phone", place(6)),
			spokenAs("Sound", "Ringtone", place(7)),
			spokenAs("More settings", tr.T("heading"), place(8)),
			spokenAs("Reset", place(9)),
			spokenAs("More settings", tr.T("heading"), place(8)),
			spokenAs("Sound", "Ringtone", place(7)),
			spokenAs("About phone", place(6)),
			spokenAs("Display", "Theme", place(5)),
			spokenAs("Brightness", place(4)),
			spokenAs("Network", "Bluetooth", place(3)),
		})
	}); err != nil {
		t.Fatal(err)
	}
	// The page changed, the focus staying: only what changed.
	if err := c.onLoop(func() error {
		_, n := c.spokenSince(0)
		v.S.Body[3].Trailing = "On"
		v.S.Body[1].Text = "Networks"
		c.Render()
		if got, want := said(c, n), spokenAs("On", tr.T("item %d of %d", 3, 9)); strings.Join(got, "|") != want {
			return fmt.Errorf("the row's value changed: %q, want %q", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A rule (a section without words) ends a group and says nothing: the row
// after it is said alone, and the one back above it under its heading.
func TestScreenReaderRuleHasNoHeading(t *testing.T) {
	c, v := headingsCore(t, "theme")
	if err := c.onLoop(func() error {
		return steps(c, v, []int{1, -1}, []string{
			spokenAs("About phone", tr.T("item %d of %d", 6, 9)),
			spokenAs("Display", "Theme", tr.T("item %d of %d", 5, 9)),
		})
	}); err != nil {
		t.Fatal(err)
	}
}

// A page that opens with the focus below a heading, or is back in front,
// is said with its title, the heading and the row (a system search opening
// a setting's page at its row too); a menu over it has no heading; on
// demand the shortcut reads the heading with the row.
func TestScreenReaderHeadingAsAPageOpens(t *testing.T) {
	c, _ := headingsCore(t, "bt")
	if err := c.onLoop(func() error {
		if got, want := said(c, 1), spokenAs("Settings", "Network", "Bluetooth", tr.T("item %d of %d", 3, 9)); strings.Join(got, "|") != want {
			return fmt.Errorf("turned on below a heading: %q, want %q", got, want)
		}
		page := newView(ui.Screen{ID: "wifi", Title: "Wi-Fi", Body: []ui.Node{
			{Kind: ui.KindItem, ID: "scan", Title: "Scan", Actions: []ui.Action{{ID: "scan", Label: "Scan", Primary: true}}},
			{Kind: ui.KindSection, Text: "Saved networks", Role: ui.RoleHeading},
			{Kind: ui.KindItem, ID: "home", Title: "Home", Subtitle: "Connected", Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}},
		}})
		page.focus = "home"
		_, n := c.spokenSince(0)
		c.sys.stack = append(c.sys.stack, page)
		c.Render()
		if got, want := said(c, n), spokenAs("Wi-Fi", "Saved networks", "Home", "Connected", tr.T("item %d of %d", 2, 2)); strings.Join(got, "|") != want {
			return fmt.Errorf("a page opened: %q, want %q", got, want)
		}
		_, n = c.spokenSince(0)
		c.sys.stack = c.sys.stack[:len(c.sys.stack)-1]
		c.Render()
		if got, want := said(c, n), spokenAs("Settings", "Network", "Bluetooth", tr.T("item %d of %d", 3, 9)); strings.Join(got, "|") != want {
			return fmt.Errorf("back: %q, want %q", got, want)
		}
		_, n = c.spokenSince(0)
		m := &menuOverlay{title: "Options", entries: []menuEntry{{label: "Copy"}, {label: "Forward"}}}
		c.pushOverlay(m)
		c.Render()
		if got, want := said(c, n), spokenAs("Options", "Copy", tr.T("item %d of %d", 1, 2)); strings.Join(got, "|") != want {
			return fmt.Errorf("a menu: %q, want %q", got, want)
		}
		c.popOverlay(m)
		c.Render()
		if err := c.settingsSet(ui.SettingReaderOnDemand, 1); err != nil {
			return err
		}
		_, n = c.spokenSince(0)
		c.Key(Key{Name: KeyA11y, Long: true})
		if got, want := said(c, n), spokenAs("Settings", "Network", "Bluetooth", tr.T("item %d of %d", 3, 9)); strings.Join(got, "|") != want {
			return fmt.Errorf("read on demand: %q, want %q", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// saysOnce does do and checks the one line the reader says after it.
func saysOnce(c *Core, do func(), want string) error {
	_, n := c.spokenSince(0)
	do()
	c.Render()
	if got := said(c, n); len(got) != 1 || got[0] != want {
		return fmt.Errorf("said %q, want %q", got, want)
	}
	return nil
}

// keySteps presses each of keys in turn and checks the one line the
// reader says after each, every one of them.
func keySteps(c *Core, keys, want []string) error {
	var errs []error
	for i, k := range keys {
		if err := saysOnce(c, func() { c.Key(Named(k)) }, want[i]); err != nil {
			errs = append(errs, fmt.Errorf("step %d (%s): %w", i+1, k, err))
		}
	}
	return errors.Join(errs...)
}

// A system menu says its headers as a page says its headings: it opens
// with its title, the header of the entry it opens on and the entry (the
// Options menu: the row's name over the row's actions); the selection
// moving into another group says that group's header before the entry,
// within a group only the entry; on demand the shortcut reads the header
// with the entry. Before 2026-12-25 the reader left the headers out.
func TestScreenReaderSaysTheMenusHeaders(t *testing.T) {
	c, v := headingsCore(t, "bt")
	place := func(i int) string { return tr.T("item %d of %d", i, 5) }
	menu := func(sel int) *menuOverlay {
		return &menuOverlay{title: "Options", sel: sel, entries: []menuEntry{
			{group: "Bluetooth", label: "Open"},
			{group: "Bluetooth", label: "Forget"},
			{group: "This page", label: "Refresh"},
			{group: "System", label: "Menu"},
			{group: "System", label: "Switch apps"},
		}}
	}
	page := spokenAs("Settings", "Network", "Bluetooth", tr.T("item %d of %d", 3, 9))
	if err := c.onLoop(func() error {
		var errs []error
		check := func(what string, err error) {
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", what, err))
			}
		}
		check("opened", saysOnce(c, func() { c.pushOverlay(menu(0)) }, spokenAs("Options", "Bluetooth", "Open", place(1))))
		check("moving", keySteps(c, []string{KeyDown, KeyDown, KeyDown, KeyDown, KeyUp, KeyUp, KeyUp, KeyEsc}, []string{
			spokenAs("Forget", place(2)),
			spokenAs("This page", "Refresh", place(3)),
			spokenAs("System", "Menu", place(4)),
			spokenAs("Switch apps", place(5)),
			spokenAs("Menu", place(4)),
			spokenAs("This page", "Refresh", place(3)),
			spokenAs("Bluetooth", "Forget", place(2)),
			page,
		}))
		check("opened on its fourth entry", saysOnce(c, func() { c.pushOverlay(menu(3)) }, spokenAs("Options", "System", "Menu", place(4))))
		check("closed", saysOnce(c, func() { c.Key(Named(KeyEsc)) }, page))
		_, n := c.spokenSince(0)
		c.openMenu(c.current(), v, false)
		c.Render()
		m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
		if !ok {
			return fmt.Errorf("the row's Options menu is a %T", c.overlays[len(c.overlays)-1])
		}
		if got, want := said(c, n), spokenAs(tr.T("Options"), "Bluetooth", "Open", tr.T("item %d of %d", 1, len(m.visible()))); strings.Join(got, "|") != want {
			errs = append(errs, fmt.Errorf("the row's Options menu: %q, want %q", got, want))
		}
		check("the row's Options menu closed", saysOnce(c, func() { c.Key(Named(KeyEsc)) }, page))
		if err := c.settingsSet(ui.SettingReaderOnDemand, 1); err != nil {
			return err
		}
		c.pushOverlay(menu(3))
		c.Render()
		_, n = c.spokenSince(0)
		c.Key(Named(KeyUp))
		c.Render()
		c.Key(Key{Name: KeyA11y, Long: true})
		if got, want := said(c, n), spokenAs("Options", "This page", "Refresh", place(3)); strings.Join(got, "|") != want {
			errs = append(errs, fmt.Errorf("read on demand: %q, want %q", got, want))
		}
		return errors.Join(errs...)
	}); err != nil {
		t.Fatal(err)
	}
}

// A menu without headers reads as before (a choice row's values beside
// it, as openChoices opens them): its title and the value it opens on,
// then each value alone, nothing of the page's heading; closed, the row
// under its heading again.
func TestScreenReaderMenuWithoutHeaders(t *testing.T) {
	c, _ := headingsCore(t, "theme")
	place := func(i int) string { return tr.T("item %d of %d", i, 3) }
	if err := c.onLoop(func() error {
		m := &menuOverlay{title: "Theme", sel: 1, anchor: "theme", entries: []menuEntry{{label: "Light"}, {label: "Dark"}, {label: "Automatic"}}}
		if err := saysOnce(c, func() { c.pushOverlay(m) }, spokenAs("Theme", "Dark", place(2))); err != nil {
			return fmt.Errorf("opened: %w", err)
		}
		return keySteps(c, []string{KeyUp, KeyDown, KeyDown, KeyEsc}, []string{
			spokenAs("Light", place(1)),
			spokenAs("Dark", place(2)),
			spokenAs("Automatic", place(3)),
			spokenAs("Settings", "Display", "Theme", tr.T("item %d of %d", 5, 9)),
		})
	}); err != nil {
		t.Fatal(err)
	}
}

// A page whose first group's heading is its title (Settings › Accounts
// over the accounts, Clock's Alarms) says the words once as it opens and
// on demand: there the heading only repeats the title said before it. A
// heading other than the title is said after it, and the focus moving
// back into the first group says its heading, the title not said then.
// The two are compared as said: an emoji is the same word with U+FE0F
// after it or without. Before 2026-12-25 the reader said them twice.
func TestScreenReaderHeadingAsTheTitle(t *testing.T) {
	c, v := readerOnPage(t, ui.Screen{ID: "accounts", Title: "Accounts", Body: []ui.Node{
		{Kind: ui.KindSection, Text: "Accounts", Role: ui.RoleHeading},
		headingRow("work", "Work"),
		headingRow("home", "Home"),
		{Kind: ui.KindSection, Text: "Add an account", Role: ui.RoleHeading},
		headingRow("kario", "Kario account"),
	}}, "work")
	place := func(i int) string { return tr.T("item %d of %d", i, 3) }
	if err := c.onLoop(func() error {
		var errs []error
		check := func(what string, err error) {
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", what, err))
			}
		}
		if got, want := said(c, 1), spokenAs("Accounts", "Work", place(1)); strings.Join(got, "|") != want {
			errs = append(errs, fmt.Errorf("turned on: said %q, want %q", got, want))
		}
		check("moving", steps(c, v, []int{1, 1, -1, 1}, []string{
			spokenAs("Home", place(2)),
			spokenAs("Add an account", "Kario account", place(3)),
			spokenAs("Accounts", "Home", place(2)),
			spokenAs("Add an account", "Kario account", place(3)),
		}))
		star := newView(ui.Screen{ID: "favourites", Title: "\u2b50 Favourites", Body: []ui.Node{
			{Kind: ui.KindSection, Text: "\u2b50\ufe0f Favourites"},
			headingRow("mum", "Mum"),
			headingRow("dad", "Dad"),
		}})
		star.focus = "mum"
		check("a page opened", saysOnce(c, func() { c.sys.stack = append(c.sys.stack, star) },
			spokenEmoji(spokenAs("\u2b50 Favourites", "Mum", tr.T("item %d of %d", 1, 2)))))
		check("back", saysOnce(c, func() { c.sys.stack = c.sys.stack[:len(c.sys.stack)-1] },
			spokenAs("Accounts", "Add an account", "Kario account", place(3))))
		check("up", steps(c, v, []int{-1}, []string{spokenAs("Accounts", "Home", place(2))}))
		if err := c.settingsSet(ui.SettingReaderOnDemand, 1); err != nil {
			return err
		}
		check("read on demand", saysOnce(c, func() { c.Key(Key{Name: KeyA11y, Long: true}) }, spokenAs("Accounts", "Home", place(2))))
		return errors.Join(errs...)
	}); err != nil {
		t.Fatal(err)
	}
}

// The command palette is titled Commands, as is its group of the apps'
// commands: read first with the selection already in that group (the
// query typed before a frame was drawn) it says the word once, and on
// demand. Its other groups' headers are said after the title; the
// selection moving into the Commands group says the header, the title
// not said then. Before 2026-12-25 it said "Commands, Commands, …".
func TestScreenReaderPaletteSaysCommandsOnce(t *testing.T) {
	c, _ := headingsCore(t, "bt")
	cmds := tr.T("Commands")
	palette := func() *menuOverlay {
		return &menuOverlay{title: cmds, palette: true, entries: []menuEntry{
			{group: tr.T("Go to"), label: "Wi-Fi"},
			{group: tr.T("Apps"), label: "Settings"},
			{group: cmds, label: "Settings · Bluetooth", search: true},
			{group: cmds, label: "Settings · Mono audio", search: true},
		}}
	}
	place := func(i, n int) string { return tr.T("item %d of %d", i, n) }
	page := spokenAs("Settings", "Network", "Bluetooth", tr.T("item %d of %d", 3, 9))
	if err := c.onLoop(func() error {
		var errs []error
		check := func(what string, err error) {
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", what, err))
			}
		}
		check("opened", saysOnce(c, func() { c.pushOverlay(palette()) }, spokenAs(cmds, tr.T("Go to"), "Wi-Fi", place(1, 2))))
		check("typed into", saysOnce(c, func() { c.Key(Runes("mono")) }, spokenAs(cmds, "Settings · Mono audio", place(1, 1))))
		check("closed", saysOnce(c, func() { c.Key(Named(KeyEsc)) }, page))
		check("opened typed into", saysOnce(c, func() { c.pushOverlay(palette()); c.Key(Runes("settings ·")) },
			spokenAs(cmds, "Settings · Bluetooth", place(1, 2))))
		check("moving", keySteps(c, []string{KeyDown, KeyBackspace, KeyDown}, []string{
			spokenAs("Settings · Mono audio", place(2, 2)),
			spokenAs(tr.T("Apps"), "Settings", place(1, 3)),
			spokenAs(cmds, "Settings · Bluetooth", place(2, 3)),
		}))
		if err := c.settingsSet(ui.SettingReaderOnDemand, 1); err != nil {
			return err
		}
		check("read on demand", saysOnce(c, func() { c.Key(Key{Name: KeyA11y, Long: true}) }, spokenAs(cmds, "Settings · Bluetooth", place(2, 3))))
		return errors.Join(errs...)
	}); err != nil {
		t.Fatal(err)
	}
}
