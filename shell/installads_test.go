package shell

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/ui"
)

// The scan for advertising and tracking runs off the loop, among the
// package operations (pkgOps): with the scan held the loop goes on and no
// dialog shows; once it is done the dialog comes, saying what it found.
func TestInstallScansOffTheLoop(t *testing.T) {
	r := newSideloader(t)
	held, release := make(chan struct{}), make(chan struct{})
	saved := scanAds
	scanAds = func(files map[string][]byte) []adscan.Finding {
		close(held)
		<-release
		return saved(files)
	}
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() {
		free()
		r.c.pkgs.w.flush(raceScale * time.Minute)
		scanAds = saved
	})

	r.ask("1.0", adServerJS, false)
	select {
	case <-held:
	case <-time.After(raceScale * time.Minute):
		t.Fatal("the package was not scanned")
	}
	loopTurns(t, r.c, "the scan")
	if o := r.shown(); o != nil {
		t.Fatalf("the dialog came before the scan was done:\n%s", o.text)
	}
	free()
	o := r.dialog("the dialog once the scan is done")
	if want := tr.T("Carries third-party advertising or tracking: %s", adServerEntry(t)); !strings.HasSuffix(o.text, "\n"+want) {
		t.Errorf("the dialog:\n%s\nwant it to end in %q", o.text, want)
	}
	r.press(o, KeyEsc)
	if err := r.answer("cancelling"); err == nil || err.Error() != ui.ErrCancelled || r.version() != "" {
		t.Fatalf("cancelling: %v, installed %q", err, r.version())
	}
}

// The dialog names the first three entries the scan matched and how many
// more there are, and says when compressed data could not be looked into.
func TestAdsWarningLines(t *testing.T) {
	var found []adscan.Finding
	for _, e := range []string{"A", "B", "A", "C", "D", "E"} {
		found = append(found, adscan.Finding{File: "main.js", Match: "x.example", Entry: e, Kind: adscan.KindAds})
	}
	unscanned := adscan.Finding{File: "data.xz", Match: "xz compression, which the scan cannot unpack", Entry: "format", Kind: adscan.KindUnscanned}
	carries := func(entries ...string) string {
		return tr.T("Carries third-party advertising or tracking: %s", strings.Join(entries, tr.T("; ")))
	}
	notChecked := tr.T("Not fully checked for third-party advertising or tracking: it has compressed data the check cannot open")
	for _, c := range []struct {
		found []adscan.Finding
		want  []string
	}{
		{nil, nil},
		{found[:3], []string{carries("A", "B")}},
		{found, []string{carries("A", "B", "C", tr.T("%d more on the list", 2))}},
		{[]adscan.Finding{unscanned}, []string{notChecked}},
		{[]adscan.Finding{unscanned, found[0], unscanned}, []string{carries("A"), notChecked}},
	} {
		if got := adsWarning(c.found); !slices.Equal(got, c.want) {
			t.Errorf("%v: %q, want %q", c.found, got, c.want)
		}
	}
}
