package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/netclock"
	"github.com/kario-os/kario/netclock/netclocktest"
	"github.com/kario-os/kario/ui"
)

func pageText(s ui.Screen) string {
	var b strings.Builder
	for _, n := range s.Body {
		b.WriteString(n.Text + "|" + n.Title + "\n")
	}
	return b.String()
}

// Until the installed apps and the catalogue first come in, the page says
// it is loading them, not that there are none.
func TestPageBeforeItsData(t *testing.T) {
	loading, noApps, noCatalog := tr.T("Loading…"), tr.T("No apps installed yet"), tr.T("The catalogue is empty")
	p := &page{server: "https://store.example", downloads: t.TempDir()}
	before := pageText(p.screen())
	if strings.Count(before, loading) != 2 || strings.Contains(before, noApps) || strings.Contains(before, noCatalog) {
		t.Errorf("before the data:\n%s", before)
	}
	p.loaded = true
	after := pageText(p.screen())
	if strings.Contains(after, loading) || !strings.Contains(after, noApps) || !strings.Contains(after, noCatalog) {
		t.Errorf("once it came in, empty:\n%s", after)
	}
	p.installed = []ui.PkgInfo{{ID: "org.example.todo", Name: "Todo", Version: "1.0"}}
	p.catalog = []entry{{ID: "org.example.todo", Name: "Todo", Version: "1.1"}}
	if got := pageText(p.screen()); strings.Contains(got, noApps) || strings.Contains(got, noCatalog) || !strings.Contains(got, "|Todo\n") {
		t.Errorf("with data:\n%s", got)
	}
	if p.fetching = 1; !p.screen().Busy {
		t.Error("a reload under way does not turn the page's spinner")
	}
	if p.fetching = 0; p.screen().Busy {
		t.Error("the spinner turns with no reload under way")
	}
	none := pageText((&page{downloads: t.TempDir()}).screen())
	if !strings.Contains(none, tr.T("No store backend configured")) || strings.Count(none, loading) != 1 {
		t.Errorf("no backend, before the installed apps:\n%s", none)
	}
}

// OK on an installed app opens its details, as on any list item.
func TestOKOnAnInstalledAppOpensItsDetails(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true, installed: []ui.PkgInfo{{ID: "org.example.todo", Name: "Todo", Version: "1.0"}}}
	var row ui.Node
	for _, n := range p.screen().Body {
		if n.ID == "p:org.example.todo" {
			row = n
		}
	}
	if a := row.PrimaryAction(); a == nil || a.ID != "detail" {
		t.Fatalf("OK on an installed app: %+v", row.Actions)
	}
}

// The row of a package being downloaded says how much came: in MB to a
// tenth, below a MB in KB as its size is.
func TestDownloadingRow(t *testing.T) {
	p := &page{downloads: t.TempDir(), loaded: true, downloading: map[string]received{},
		catalog: []entry{{ID: "org.example.todo", Name: "Todo", Version: "1.1", Developer: "Example", Size: 32 << 20}}}
	subtitle := func() string {
		for _, n := range p.screen().Body {
			if n.ID == "s:org.example.todo" {
				return n.Subtitle
			}
		}
		return ""
	}
	for _, c := range []struct {
		got, total int64
		want       string
	}{
		{0, 32 << 20, tr.T("Downloading %d%% (%s / %s MB)", 0, "0", "32")},
		{15099495, 32 << 20, tr.T("Downloading %d%% (%s / %s MB)", 45, "14.4", "32")},
		{32 << 20, 32 << 20, tr.T("Downloading %d%% (%s / %s MB)", 100, "32", "32")},
		{10240, 20736, tr.T("Downloading %d%% (%d / %d KB)", 49, 10, 21)},
	} {
		p.downloading["org.example.todo@1.1"] = received{c.got, c.total}
		if got := subtitle(); got != c.want {
			t.Errorf("%d of %d bytes: %q, want %q", c.got, c.total, got, c.want)
		}
	}
	delete(p.downloading, "org.example.todo@1.1")
	if got, want := subtitle(), tr.T("Version %s · %s · %d KB", "1.1", "Example", 32<<10); got != want {
		t.Errorf("downloaded: %q, want %q", got, want)
	}
}

// A phone whose clock is behind takes the store's certificate for not valid
// yet: where the catalogue goes, the page says the phone's date is wrong,
// not that the store cannot be reached; a store away still cannot be.
func TestCatalogueWhenTheClockIsBehind(t *testing.T) {
	t.Run("not valid yet", func(t *testing.T) {
		b := &fakeBackend{}
		s := startStore(t, b, netclocktest.NotValidYet(t, b.handler()).URL)
		if !s.until(5*time.Second, func() bool { return strings.Contains(pageText(s.page), netclock.Text()) }) {
			t.Fatalf("the page:\n%s", pageText(s.page))
		}
	})
	t.Run("away", func(t *testing.T) {
		away := httptest.NewServer(http.NotFoundHandler())
		away.Close()
		s := startStore(t, &fakeBackend{}, away.URL)
		if !s.until(5*time.Second, func() bool { return strings.Contains(pageText(s.page), "connection refused") }) ||
			strings.Contains(pageText(s.page), netclock.Text()) {
			t.Fatalf("the page:\n%s", pageText(s.page))
		}
	})
}
