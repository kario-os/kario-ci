package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// skuJSONs are every SKU's sku.json as tools/sku.py writes it: this tree's
// and, where it is checked out next to it, kario-internal's.
func skuJSONs(t *testing.T) []SKU {
	t.Helper()
	path := os.Getenv("KARIO_SKU_PATH")
	if internal, err := filepath.Abs("../../kario-internal/sku"); err == nil && !skuPathNames(path, internal) {
		if fi, err := os.Stat(internal); err == nil && fi.IsDir() && path == "" {
			path = internal
		} else if err == nil && fi.IsDir() {
			path = internal + ":" + path
		}
	}
	cmd := exec.Command("python3", "-c", `import json, sys
sys.path.insert(0, "tools")
import sku
print(json.dumps([sku.sku_json(sku.resolve(s)) for s in sku.names("skus")]))`)
	cmd.Dir, cmd.Env = "..", append(os.Environ(), "KARIO_SKU_PATH="+path)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("no python3")
	}
	if err != nil {
		t.Fatalf("tools/sku.py: %v\n%s", err, stderr.String())
	}
	var skus []SKU
	if err := json.Unmarshal(out, &skus); err != nil || len(skus) == 0 {
		t.Fatalf("tools/sku.py: %v: %s", err, out)
	}
	return skus
}

// skuPathNames says whether the KARIO_SKU_PATH value path names dir already
// (kario-internal's make test sets it to its sku/): tools/sku.py refuses a
// directory named twice.
func skuPathNames(path, dir string) bool {
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	for _, d := range filepath.SplitList(path) {
		if got, err := filepath.EvalSymlinks(d); err == nil && got == want {
			return true
		}
	}
	return false
}

// defines are the #define NAME NUMBER lines of a C header.
func defines(t *testing.T, path string) map[string]float64 {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, m := range regexp.MustCompile(`(?m)^#define (\w+) ([0-9.]+)$`).FindAllStringSubmatch(string(raw), -1) {
		out[m[1]], _ = strconv.ParseFloat(m[2], 64)
	}
	return out
}

// The OnePlus 6T's pages never drew: its 1026x1892 body at 4.5 was over
// phone-webview's 1920 x 4 (47 §14.29). Every SKU's web view, as the Shell
// sizes it, is one phone-webview opens: the bounds are one set in
// webview/bounds.h, the Shell and tools/sku.py, and bounds.h's own check
// (bounds_test.c, built here) takes each SKU's view.
func TestWebViewBounds(t *testing.T) {
	c := defines(t, "../webview/bounds.h")
	for name, want := range map[string]float64{"VIEW_SIDE_MIN": webSideMin, "VIEW_SIDE_MAX": webSideMax,
		"VIEW_SCALE_MIN": webScaleMin, "VIEW_SCALE_MAX": webScaleMax} {
		if got, ok := c[name]; !ok || got != want {
			t.Errorf("webview/bounds.h %s = %v (%v), the Shell's is %v", name, got, ok, want)
		}
	}
	raw, err := os.ReadFile("../tools/sku.py")
	if err != nil {
		t.Fatal(err)
	}
	if m := regexp.MustCompile(`(?m)^PANEL_MAX = (\d+)$`).FindSubmatch(raw); m == nil || string(m[1]) != strconv.Itoa(webSideMax) {
		t.Errorf("tools/sku.py PANEL_MAX %q, the Shell's webSideMax is %d", m, webSideMax)
	}
	if !ScaleOK(webScaleMin) || !ScaleOK(webScaleMax) || ScaleOK(webScaleMin-0.01) || ScaleOK(webScaleMax+0.01) {
		t.Errorf("ScaleOK takes other scales than %d..%d", webScaleMin, webScaleMax)
	}
	if _, err := LoadSKUFile(writeTemp(t, `{"device":"bar-t9","width":1080,"height":4097,"scale":4.5}`)); err == nil {
		t.Error("a panel taller than webSideMax loaded")
	}

	check := func(string, int, int, float64) bool { return true }
	if cc, err := exec.LookPath("cc"); err != nil {
		t.Log("no cc: bounds.h's own check not run")
	} else {
		bin := filepath.Join(t.TempDir(), "bounds_test")
		if out, err := exec.Command(cc, "-Wall", "-Wextra", "-Werror", "-o", bin, "../webview/bounds_test.c").CombinedOutput(); err != nil {
			t.Fatalf("cc bounds_test.c: %v\n%s", err, out)
		}
		if out, err := exec.Command(bin).CombinedOutput(); err != nil {
			t.Errorf("bounds_test: %v\n%s", err, out)
		}
		check = func(what string, w, h int, s float64) bool {
			err := exec.Command(bin, strconv.Itoa(w), strconv.Itoa(h), strconv.FormatFloat(s, 'g', -1, 64)).Run()
			var exit *exec.ExitError
			if err != nil && !errors.As(err, &exit) {
				t.Fatalf("%s: bounds_test: %v", what, err)
			}
			return err == nil
		}
	}
	for _, g := range []struct {
		w, h int
		s    float64
		ok   bool
	}{{1026, 1892, 4.5, true}, {webSideMax, webSideMax, webScaleMax, true}, {webSideMin, webSideMin, webScaleMin, true},
		{webSideMax + 1, 512, 2, false}, {456, webSideMin - 1, 2, false}, {456, 512, webScaleMax + 0.5, false}, {0, 0, 0, false}, {-1, 512, 2, false}} {
		what := fmt.Sprintf("%dx%d at %g", g.w, g.h, g.s)
		if webSizeOK(g.w, g.h, g.s) != g.ok || check(what, g.w, g.h, g.s) != g.ok {
			t.Errorf("%s: the Shell takes it %v, bounds.h %v, want %v", what, webSizeOK(g.w, g.h, g.s), check(what, g.w, g.h, g.s), g.ok)
		}
	}

	skus := skuJSONs(t)
	// The largest panel at the largest scale, and at the smallest.
	skus = append(skus, SKU{ID: "largest", Device: "bar-t9", Width: webSideMax, Height: webSideMax, Scale: webScaleMax},
		SKU{ID: "largest-1x", Device: "bar-qwerty", Width: webSideMax, Height: webSideMax, Scale: webScaleMin})
	for _, s := range skus {
		dev, ok := s.SKUDevice()
		if !ok {
			t.Errorf("%s: no form factor %q", s.ID, s.Device)
			continue
		}
		w, h, scale := (&Core{screenDev: dev, cfg: Config{SKU: s}}).webSize()
		what := fmt.Sprintf("%s: web view %dx%d at %g", s.ID, w, h, scale)
		if !webSizeOK(w, h, scale) || !check(what, w, h, scale) {
			t.Errorf("%s: phone-webview refuses it (%d..%d px a side, scale %d..%d)", what, webSideMin, webSideMax, webScaleMin, webScaleMax)
		}
	}
}

// A page's CSS pixel is drawn about as big as other phones' browsers draw
// it, 0.165 mm, whatever the Shell's own scale (report 018 §7.1: on the
// 6T, at its 4.5, pages were 228 CSS pixels wide, Bing's search box off the
// screen's middle and over its edge): the 6T's pages are 360 to 412 CSS
// pixels wide, as Android's are. The panel's millimetres are the SKU's
// only where the renderer draws the SKU's panel, not a preview's.
func TestWebPageScale(t *testing.T) {
	const sixT = `{"device":"bar-t9","width":1080,"height":2180,"scale":4.5,"width_mm":68,"height_mm":137.88}`
	for _, tc := range []struct {
		name   string
		screen Device
		sku    string
		mm     float64 // the panel's width as drawn
		lo, hi float64 // CSS pixels across the page, 0: any
	}{
		{"the 6T", Device{Width: 1080, Height: 2180, Scale: 4.5}, sixT, 68, 360, 412},
		{"the 2.8\" 480x640 target", Device{Width: 480, Height: 640, Scale: 2}, `{}`, 42.7, 0, 0},
		{"a 640x480 2.8\" panel", Device{Width: 640, Height: 480, Scale: 2}, `{}`, 56.9, 0, 0},
		{"a 480x640 preview of the 6T", Device{Width: 480, Height: 640, Scale: 2}, sixT, 42.7, 0, 0},
	} {
		c := &Core{screenDev: tc.screen}
		if err := json.Unmarshal([]byte(tc.sku), &c.cfg.SKU); err != nil {
			t.Fatal(err)
		}
		w, h, s := c.webSize()
		css := float64(w) / s
		px := tc.mm / float64(tc.screen.Width) * s
		if px < 0.157 || px > 0.173 || tc.lo > 0 && (css < tc.lo || css > tc.hi) {
			t.Errorf("%s: a page %dx%d at %g: %.1f CSS pixels wide, each %.3f mm (want 0.157 to 0.173 mm)", tc.name, w, h, s, css, px)
		}
		if !webSizeOK(w, h, s) {
			t.Errorf("%s: phone-webview refuses %dx%d at %g", tc.name, w, h, s)
		}
	}
}

func writeTemp(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "sku.json")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A view phone-webview refuses, or one the Shell does not ask for since
// its size is out of bounds, says so on the page and to the app instead
// of "Opening the web page…" for ever.
func TestWebViewRefusedSaysWhy(t *testing.T) {
	c := loopCore(t, t.TempDir())
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]net.Conn, 2)
	for i, name := range []string{"ctl", "webview"} {
		f := os.NewFile(uintptr(fds[i]), name)
		conns[i], err = net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		defer conns[i].Close()
	}
	conn, theirs := conns[0], conns[1]
	// sent is what the Shell wrote to the web process since the last call.
	sent := func() []map[string]any {
		var out []map[string]any
		buf := make([]byte, 1<<16)
		for {
			_ = theirs.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			n, err := theirs.Read(buf)
			if err != nil {
				return out
			}
			var m map[string]any
			if json.Unmarshal(buf[:n], &m) == nil {
				out = append(out, m)
			}
		}
	}
	dev, _ := DeviceByID("bar-t9")
	for _, tc := range []struct {
		screen Device
		open   bool // the Shell asks phone-webview, which refuses
	}{
		{Device{Width: 1080, Height: 2180, Scale: 4.5}, true},
		{Device{Width: 9000, Height: 9000, Scale: 4.5}, false},
	} {
		err := c.onLoop(func() error {
			fg := c.fg
			a := webPage(c, "https://bing.com")
			p := &webProc{app: a, ctl: conn.(*net.UnixConn)}
			c.webprocs[a.M.ID] = p
			defer func() {
				delete(c.webprocs, a.M.ID)
				delete(c.webviews, webKey(a, a.top(), &a.top().S.Body[0]))
				c.apps, c.fg = c.apps[:len(c.apps)-1], fg
			}()
			c.screenDev = tc.screen
			c.Frame(dev)
			w, h, s := c.webSize()
			got := sent()
			if tc.open {
				if len(got) != 1 || got[0]["t"] != "open" || got[0]["w"] != float64(w) || got[0]["h"] != float64(h) || got[0]["scale"] != s {
					return fmt.Errorf("%dx%d: sent %v", tc.screen.Width, tc.screen.Height, got)
				}
				c.webMessage(p, webMsg{T: "refused", View: int(got[0]["view"].(float64))}, nil)
			} else if len(got) != 0 {
				return fmt.Errorf("%dx%d: a view out of bounds was asked for: %v", tc.screen.Width, tc.screen.Height, got)
			}
			why := tr.T("The web view cannot draw pages at this screen's size (%d×%d at %g)", w, h, s)
			shown, err := webWaiting(c.Frame(dev))
			if err != nil {
				return err
			}
			if shown != why {
				return fmt.Errorf("%dx%d: the page shows %q, want %q", tc.screen.Width, tc.screen.Height, shown, why)
			}
			ev, err := webEvents(a)
			if err != nil {
				return err
			}
			if len(ev) != 1 || ev[0] != (ui.WebState{Screen: "page", Node: "web", URL: "https://bing.com", Error: why}) {
				return fmt.Errorf("%dx%d: web events %+v", tc.screen.Width, tc.screen.Height, ev)
			}
			if got := sent(); len(got) != 0 {
				return fmt.Errorf("%dx%d: sent again %v", tc.screen.Width, tc.screen.Height, got)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
