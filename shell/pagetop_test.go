package shell

import (
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// aboutPage is About phone as Settings makes it: the system's name, then
// rows of which none takes the focus, the crash list OK's.
func aboutPage() ui.Screen {
	s := ui.Screen{ID: "about", Title: "About phone", Center: "crashes", Actions: []ui.Action{{ID: "crashes", Label: "Crashes"}},
		Body: []ui.Node{{Kind: ui.KindText, Style: ui.StyleBig, Text: "Kario"}}}
	for i, r := range []string{"Version", "Product", "UI protocol", "Screen", "Keypad", "Kernel", "Installed apps", "Uptime", "IMEI", "Last restart"} {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("r", i), Title: r, Trailing: "0.6.0"})
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "crashes", Title: "App crashes", Trailing: "0 records"})
	return s
}

// On the panel the pixel renderer is, ↑ ↓ step a page where nothing takes
// the focus through as a tall block (80% of the body a key) where the text
// layout shows all of it and so has no scroll to give: About phone's rows
// below a small screen come into view, and its top again. At either end a
// bump; the text layout stays as it was.
func TestPageWithoutFocusStepsOnThePanel(t *testing.T) {
	c := loopCore(t, t.TempDir())
	v := newView(aboutPage())
	dev, _ := DeviceByID("bar-t9")
	_ = c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		c.sys.stack = append(c.sys.stack, v)
		c.Render()
		c.Frame(dev)
		c.renderer = &RendererInfo{Features: []string{"kms", "layout"}}
		l := &Layout{Screen: v.frameScreen, Area: 200}
		for range v.S.Body {
			l.Nodes = append(l.Nodes, LayoutNode{Y: l.Content, H: 30})
			l.Content += 34
		}
		c.layout = l
		return nil
	})
	if s := screenOf(c); !strings.Contains(s, "App crashes") || !strings.Contains(s, "Kario") {
		t.Fatalf("the text layout does not show all of the page:\n%s", s)
	}
	pos := func() (p float64) {
		_ = c.onLoop(func() error { p = c.Frame(dev).Scroll.Pos; return nil })
		return p
	}
	if p := pos(); p != 0 {
		t.Fatalf("opened at %v", p)
	}
	step := 0.8 * 200 / (12*34 - 200)
	keys := []string{KeyDown, KeyDown, KeyDown, KeyUp, KeyUp, KeyUp}
	want := []float64{step, 1, 1, 1 - step, 0, 0}
	bumps := []string{"", "", "0,1", "", "", "0,-1"}
	for i, k := range keys {
		b := pressed(c, k)[0]
		if p := pos(); math.Abs(p-want[i]) > 1e-9 || b != bumps[i] {
			t.Errorf("key %d (%s): at %v, bump %q; want %v, %q", i+1, k, p, b, want[i], bumps[i])
		}
	}
	var scroll int
	_ = c.onLoop(func() error { scroll = v.scroll; return nil })
	if scroll != 0 {
		t.Errorf("the text layout scrolled to %d", scroll)
	}
}

// On phone-paint, About phone's first frame shows the system's name and
// the Version row whole on each form factor's panel, though the page is
// taller than its body: nothing on it takes the focus, which the renderer
// would scroll into view.
func TestPageWithoutFocusOpensAtItsTopOnPhonePaint(t *testing.T) {
	paint := prebuilt.Paint(t)
	for _, id := range []string{"bar-t9", "bar-qwerty", "communicator"} {
		t.Run(id, func(t *testing.T) {
			dev, _ := DeviceByID(id)
			c, g, _ := paintCore(t, paint, dev)
			r := &Runner{C: c, GUI: g, Out: io.Discard, Scale: 1}
			c.sys.stack = append(c.sys.stack, newView(aboutPage()))
			for _, row := range []string{"Kario", "Version"} {
				if err := r.inView(row); err != nil {
					t.Error(err)
				}
			}
			if l := c.layout; l == nil || l.Content <= l.Area {
				t.Errorf("the page all shows (%+v): nothing to scroll away", l)
			}
		})
	}
}
