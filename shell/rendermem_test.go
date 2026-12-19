package shell

import (
	"bytes"
	"io"
	"log"
	"testing"
	"time"
)

type bufCloser struct{ *bytes.Buffer }

func (bufCloser) Close() error { return nil }

// The renderer is told the memory level when it changes, where it takes
// it (feature "memory"): tight once however many checks find it tight, low
// and fine again once each, nothing while it stays fine (the renderer
// starts out fine); a renderer without the feature is told nothing.
func TestRendererMemoryLevel(t *testing.T) {
	saved := readMemOf
	t.Cleanup(func() { readMemOf = saved })
	recordOOMScores(t)
	for _, feature := range []string{"memory", "power"} {
		var sent bytes.Buffer
		c := &Core{log: log.New(io.Discard, "", 0)}
		c.gui = &GUI{c: c, in: bufCloser{&sent}, info: RendererInfo{Features: []string{feature}}}
		for _, availKB := range []int{900, 120, 130, 50, 900, 900} {
			readMemOf = func(*Core) memState { return memState{totalKB: 1000, availKB: availKB, psi: -1} }
			c.lowMem.checked, c.lowMem.killed = time.Time{}, time.Time{}
			c.checkMemory()
		}
		want := `{"level":"tight","t":"memory"}` + "\n" + `{"level":"low","t":"memory"}` + "\n" + `{"level":"fine","t":"memory"}` + "\n"
		if feature != "memory" {
			want = ""
		}
		if sent.String() != want {
			t.Errorf("a renderer with %q was sent %q, want %q", feature, sent.String(), want)
		}
	}
}
