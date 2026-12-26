package chargercmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

const movingAdvice = "The phone starts once it is done; this start takes longer. Nothing is erased, and if the phone switches off it goes on at the next start."

// newMovingRig is the screen of --data-moving, its file in a test's
// directory: movingFile writes it.
func newMovingRig(t *testing.T) *lockedRig {
	t.Helper()
	r := newLockedRig(t, "")
	r.d.moving = filepath.Join(t.TempDir(), "moving")
	return r
}

func (r *lockedRig) movingFile(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(r.d.moving, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The move's screen says how far phone-datakeys is, N of M folders, from
// the file it keeps, read again at each tick, and that the phone starts
// after; a title, no choice, the status bar's clock and battery. The log
// says how far at each change. The file gone (phone-datakeys done), it
// keeps what it said last.
func TestDataMovingSaysHowFar(t *testing.T) {
	r := newMovingRig(t)
	r.movingFile(t, "moved=0\nof=14\nnow=shell\n")
	r.d.begin(r.at(0), power.Supply{Level: 47, Charging: true, Source: power.USB}, true)
	f := r.scr.last(t)
	if f.T != "frame" || f.Screen != "datamoving" || f.Title != "Encrypting the data" || f.Focus != -1 || f.Soft != [3]string{} || f.Lang != "en" {
		t.Errorf("frame %+v", f)
	}
	if got, want := page(f), "Moving your data into encryption: 0 of 14 folders|"+movingAdvice; got != want {
		t.Errorf("page\n%q\nwant\n%q", got, want)
	}
	if f.Body[1].Style != ui.StyleDim || f.Status.Time != "07:30" || f.Status.Battery != 47 || !f.Status.Charging {
		t.Errorf("style %q, status %+v", f.Body[1].Style, f.Status)
	}
	r.movingFile(t, "moved=5\nof=14\nnow=media\n")
	r.d.tick(r.at(time.Second), power.Supply{Level: 47}, true)
	r.d.tick(r.at(2*time.Second), power.Supply{Level: 47}, true)
	if got := page(r.scr.last(t)); !strings.HasPrefix(got, "Moving your data into encryption: 5 of 14 folders|") {
		t.Errorf("after the file changed: %q", got)
	}
	if err := os.Remove(r.d.moving); err != nil {
		t.Fatal(err)
	}
	r.d.tick(r.at(3*time.Second), power.Supply{Level: 47}, true)
	if got := page(r.scr.last(t)); !strings.HasPrefix(got, "Moving your data into encryption: 5 of 14 folders|") {
		t.Errorf("after the file went: %q", got)
	}
	want := "data moving into encryption: 0 of 14 folders|data moving into encryption: 5 of 14 folders"
	if got := strings.Join(r.logs, "|"); got != want || len(r.acts) != 0 {
		t.Errorf("log %q, want %q; acts %v", got, want, r.acts)
	}
}

// A file not there yet, or not one phone-datakeys writes: the screen says
// the move without how far, the log why.
func TestDataMovingWithoutTheFile(t *testing.T) {
	for _, text := range []string{"", "moved=3\nof=2\n"} {
		r := newMovingRig(t)
		if text != "" {
			r.movingFile(t, text)
		}
		r.d.begin(r.at(0), power.Supply{}, false)
		if got, want := page(r.scr.last(t)), "Moving your data into encryption…|"+movingAdvice; got != want {
			t.Errorf("%q: page %q, want %q", text, got, want)
		}
		if len(r.logs) != 1 || !strings.HasPrefix(r.logs[0], "data moving into encryption: ") || !strings.Contains(r.logs[0], r.d.moving) {
			t.Errorf("%q: log %q", text, r.logs)
		}
	}
}

// Keys only light the screen: there is nothing to choose, nothing is
// done. It goes off lockedScreenTime after the last key, as the data
// locked screen does, and a key lights it again.
func TestDataMovingKeysOnlyLightIt(t *testing.T) {
	r := newMovingRig(t)
	r.movingFile(t, "moved=1\nof=3\nnow=media\n")
	r.d.begin(r.at(0), power.Supply{}, false)
	before := page(r.scr.last(t))
	for _, k := range []string{"enter", "power", "down", "voldown", "up", "esc"} {
		r.d.key(r.at(time.Second), k)
	}
	if got := page(r.scr.last(t)); got != before || len(r.acts) != 0 || r.d.leaving != "" {
		t.Errorf("after the keys: %q, acts %v, leaving %q", got, r.acts, r.d.leaving)
	}
	r.d.tick(r.at(time.Second+lockedScreenTime), power.Supply{}, false)
	r.d.key(r.at(2*time.Minute), "power")
	if strings.Join(r.scr.changes, ",") != "on,off,on" || len(r.acts) != 0 {
		t.Errorf("changes %v, acts %v", r.scr.changes, r.acts)
	}
}

// Every word of the screen is translated (zh-Hans, the default, zh-Hant,
// es): none is the English.
func TestDataMovingIsTranslated(t *testing.T) {
	words := func(r *lockedRig) []string {
		r.movingFile(t, "moved=2\nof=9\nnow=apps\n")
		r.d.begin(r.at(0), power.Supply{}, false)
		f := r.scr.last(t)
		out := []string{f.Title, f.Body[0].Text, f.Body[1].Text}
		r.d.progress.Of = 0
		return append(out, r.d.frame(r.at(0)).Body[0].Text)
	}
	english := words(newMovingRig(t))
	for _, lang := range []string{i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		r := newMovingRig(t)
		i18n.SetLang(lang)
		for i, w := range words(r) {
			if w == english[i] || w == "" {
				t.Errorf("%s: %q not translated", lang, english[i])
			}
		}
	}
}
