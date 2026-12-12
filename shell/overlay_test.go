package shell

import (
	"testing"
	"time"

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
