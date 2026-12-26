package shell

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/ui"
)

// loopStateCore is a Shell on the state directory state with its loop
// running, as a Shell started again on the device.
func loopStateCore(t *testing.T, state string) *Core {
	t.Helper()
	keepLocale(t)
	c, _ := stateCore(t, state)
	t.Cleanup(func() { releaseShell(c) })
	runLoop(t, c)
	return c
}

// openEmojiPage opens the symbol table in v's field f and turns past its
// three pages of symbols to the first of emoji; on c's loop.
func openEmojiPage(c *Core, v *View) (*symOverlay, []string, error) {
	c.sys.stack = []*View{v}
	c.ime.SetMode(ime.En)
	c.Key(Named(KeySym))
	o, ok := c.overlays[len(c.overlays)-1].(*symOverlay)
	if !ok {
		return nil, nil, fmt.Errorf("Chr opened %T, not the symbol table", c.overlays[len(c.overlays)-1])
	}
	for range 3 {
		c.Key(Named(KeyTab))
	}
	f := o.frame(c)
	if want := tr.T("Emoji %d/%d · * next page", 1, 4); f.Title != want {
		return nil, nil, fmt.Errorf("three pages on the table is %q, want %q", f.Title, want)
	}
	var items []string
	for _, it := range f.Items {
		items = append(items, it.Text)
	}
	return o, items, nil
}

func inputView() *View {
	return newView(ui.Screen{ID: "t", Body: []ui.Node{{Kind: ui.KindInput, ID: "f"}}})
}

// The symbol table's pages of emoji follow its symbols': the first starts
// with the most used emoji, U+1F602, 24 to a page, and OK puts it in the
// field.
func TestSymbolTableTypesAnEmoji(t *testing.T) {
	c := loopCore(t, t.TempDir())
	if err := c.onLoop(func() error {
		v := inputView()
		_, items, err := openEmojiPage(c, v)
		if err != nil {
			return err
		}
		if len(items) != 24 || items[0] != "\U0001F602" {
			return fmt.Errorf("the first page of emoji: %q", items)
		}
		c.Key(Named(KeyEnter))
		if got := fieldText(v, "f"); got != "\U0001F602|" {
			return fmt.Errorf("the field after OK: %q", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// An emoji put in from the table comes first on its first page of emoji
// the next time, ahead of the most used, and again once the Shell has
// started anew: the input method's user dictionary keeps it on the device.
func TestSymbolTableRecentEmojiFirst(t *testing.T) {
	state := t.TempDir()
	heart := "\U0001F60D"
	c := loopStateCore(t, state)
	if err := c.onLoop(func() error {
		v := inputView()
		o, items, err := openEmojiPage(c, v)
		if err != nil {
			return err
		}
		i := slices.Index(items, heart)
		if i < 1 {
			return fmt.Errorf("%q not on the first page of emoji after the first: %q", heart, items)
		}
		for range i {
			c.Key(Named(KeyRight))
		}
		if o.sel != i {
			return fmt.Errorf("emoji %d chosen, want %d", o.sel, i)
		}
		c.Key(Named(KeyEnter))
		if got := fieldText(v, "f"); got != heart+"|" {
			return fmt.Errorf("the field after OK: %q", got)
		}
		_, items, err = openEmojiPage(c, v)
		if err != nil {
			return err
		}
		c.Key(Named(KeyEsc))
		if len(items) < 2 || items[0] != heart || items[1] != "\U0001F602" || slices.Contains(items[1:], heart) {
			return fmt.Errorf("the next time: %q, want %q first, then the most used", items, heart)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !c.ime.flush(time.Minute) {
		t.Fatal("the user dictionary still being written after a minute")
	}
	again := loopStateCore(t, state)
	if err := again.onLoop(func() error {
		_, items, err := openEmojiPage(again, inputView())
		if err != nil {
			return err
		}
		if items[0] != heart {
			return fmt.Errorf("started again: %q, want %q first", items, heart)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
