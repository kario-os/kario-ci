package shell

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// pixelForms are the form factors make pixel-selftest runs the script on
// (the Makefile's FORM_FACTORS).
func pixelForms(t *testing.T) []Device {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	var forms []Device
	for _, l := range strings.Split(string(raw), "\n") {
		ids, ok := strings.CutPrefix(l, "FORM_FACTORS :=")
		if !ok {
			continue
		}
		for _, id := range strings.Fields(ids) {
			d, ok := DeviceByID(id)
			if !ok {
				t.Fatalf("Makefile: FORM_FACTORS names %q, not a form factor", id)
			}
			forms = append(forms, d)
		}
	}
	if len(forms) == 0 {
		t.Fatal("Makefile: no FORM_FACTORS")
	}
	return forms
}

// paintBars are the heights of the status bar and the soft keys in
// logical pixels, as phone-paint draws and hits them.
func paintBars(t *testing.T) (status, soft float64) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "paint", "src", "design.rs"))
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) float64 {
		m := regexp.MustCompile(`(?m)^pub const ` + name + `: f32 = ([0-9.]+);`).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("paint/src/design.rs: no %s", name)
		}
		v, _ := strconv.ParseFloat(string(m[1]), 64)
		return v
	}
	return get("STATUS_H"), get("SOFT_H")
}

// touchFormLint is where the touch steps of script aim at a point that is
// not where it is on every one of forms that the step runs on (a
// require-tall above it in its case skips the shorter ones). A point in
// logical pixels keeps its place only near the edge it is counted from:
// counted from the top, above the soft keys (soft high); from the bottom (a
// negative y), below the status bar (status high); across, inside the
// frame; and on the soft keys, a third of the width each, x is a
// percentage. Percentages and rows, keys and progress bars, found on the
// screen as laid out, are left to the run.
func touchFormLint(script string, forms []Device, status, soft float64) []string {
	var errs []string
	kase, tall := "", 0
	for i, l := range strings.Split(script, "\n") {
		l = strings.TrimSpace(l)
		cmd, arg, _ := strings.Cut(l, " ")
		switch {
		case strings.HasPrefix(l, partMark):
			kase, tall = "", 0
		case strings.HasPrefix(l, "== "):
			kase, tall = strings.TrimPrefix(l, "== "), 0
		case cmd == "require-tall":
			tall, _ = strconv.Atoi(strings.TrimSpace(arg))
		case cmd == "touch":
			for _, e := range touchOffForms(arg, forms, tall, status, soft) {
				errs = append(errs, fmt.Sprintf("line %d: %q %s", i+1, kase, e))
			}
		}
	}
	return errs
}

// touchOffForms is touchFormLint's for one touch step's gesture.
func touchOffForms(arg string, forms []Device, tall int, status, soft float64) []string {
	kind, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	for _, found := range []string{"row ", "key ", "bar "} {
		if kind != "swipe" && kind != "swipe-hold" && strings.HasPrefix(rest, found) {
			return nil
		}
	}
	f := strings.Fields(rest)
	pct := func(s string) bool { return strings.HasSuffix(s, "%") }
	var errs []string
	for _, d := range forms {
		r := &Runner{C: &Core{screenDev: d}}
		w, h := r.touchSize()
		if h < float64(tall) {
			continue
		}
		g, err := r.gestureOf(arg)
		if err != nil {
			return []string{fmt.Sprintf("touch %s: %v", arg, err)}
		}
		for i, p := range g.pts {
			xs, ys := f[2*i], f[2*i+1]
			var why string
			switch {
			case !pct(xs) && (p[0] < 0 || p[0] >= w):
				why = fmt.Sprintf("x %s is outside its %.0fx%.0f frame: aim inside it, or give a percentage", xs, w, h)
			case pct(ys):
			case !strings.HasPrefix(ys, "-") && p[1] >= h-soft:
				why = fmt.Sprintf("y %s is not above the soft keys of its %.0fx%.0f frame (from y %.0f): aim above them, or say require-tall %d",
					ys, w, h, h-soft, int(math.Floor(p[1]+soft))+1)
			case strings.HasPrefix(ys, "-") && p[1] < status:
				why = fmt.Sprintf("y %s is %.0f from the top of its %.0fx%.0f frame, not below the status bar (%.0f high): aim lower, or say require-tall %d",
					ys, p[1], w, h, status, int(math.Ceil(status-(p[1]-h))))
			case !pct(xs) && p[1] >= h-soft:
				why = fmt.Sprintf("x %s is on the soft keys, a third of the %.0f-wide frame each: give a percentage", xs, w)
			}
			if why != "" {
				errs = append(errs, fmt.Sprintf("on %s: touch %s: %s", d.ID, arg, why))
			}
		}
	}
	return errs
}

// The touch steps of the selftest aim where they mean on every form
// factor make pixel-selftest runs them on: the go test of the package and
// make selftest draw no pixels and skip them (require-touch).
func TestScriptTouchOnEveryForm(t *testing.T) {
	status, soft := paintBars(t)
	for _, e := range touchFormLint(SelftestScript, pixelForms(t), status, soft) {
		t.Error("selftest.script " + e)
	}
}

func TestTouchFormLint(t *testing.T) {
	status, soft := paintBars(t)
	forms := pixelForms(t)
	for _, c := range []struct{ script, want string }{
		{"#part touch\n== pull\nrequire-touch\ntouch swipe 120 6 120 90\nat sys.notifs\nkey last\ntouch swipe 120 200 120 140\nat sys.idle\n",
			`line 7: "pull" on communicator: touch swipe 120 200 120 140: y 200 is not above the soft keys of its 500x220 frame (from y 200): aim above them, or say require-tall 221`},
		{"#part touch\n== pull\nrequire-touch\ntouch swipe 120 6 120 90\nat sys.notifs\nkey last\ntouch swipe 120 160 120 100\nat sys.idle\n", ""},
		{"== pull\nrequire-touch\nrequire-tall 221\ntouch swipe 120 200 120 140\n", ""},
		{"== pull\nrequire-touch\ntouch swipe 120 200 120 140\nrequire-tall 221\n", `line 3: "pull" on communicator: touch swipe 120 200 120 140: y 200`},
		{"== tall\nrequire-tall 300\n== short\ntouch tap 60 210\n", `line 4: "short" on communicator: touch tap 60 210: y 210`},
		{"== tall\nrequire-tall 300\n#part p\n== short\ntouch long 60 230\n", `line 5: "short" on bar-qwerty: touch long 60 230: y 230`},
		// Rows are where the run lays them out: the communicator's list
		// shows fewer of them (make pixel-selftest FORM_FACTORS=communicator).
		{"== soft keys\nrequire-touch\ntouch tap 50% -6\ntouch tap row \u84dd\u7259\ntouch tap 50% 26\ntouch swipe 15 120 42 122\n", ""},
		{"== keys\ntouch tap key #\ntouch long key 0\ntouch tap bar 75%\ntouch long row Wi-Fi\n", ""},
		{"== grid\ntouch tap 92% 92%\ntouch swipe 50% 95% 50% 5% 200\n", ""},
		{"== up\ntouch tap 50% -210\n", `line 2: "up" on communicator: touch tap 50% -210: y -210 is 10 from the top of its 500x220 frame, not below the status bar (16 high): aim lower, or say require-tall 226`},
		{"== wide\ntouch swipe 300 100 20 100\n", `line 2: "wide" on bar-t9: touch swipe 300 100 20 100: x 300 is outside its 240x320 frame`},
		{"== soft\ntouch tap 120 -6\n", `line 2: "soft" on bar-t9: touch tap 120 -6: x 120 is on the soft keys`},
		{"== typo\ntouch tap 1\n", `line 2: "typo" touch tap 1: tap <x> <y>`},
		{"== hold\ntouch swipe-hold 50% -6 50% -106 300\n", ""},
		{"== hold\ntouch swipe-hold 120 -6 120 -106 300\n", `line 2: "hold" on bar-t9: touch swipe-hold 120 -6 120 -106 300: x 120 is on the soft keys`},
		{"== hold\ntouch swipe-hold row Wi-Fi\n", `line 2: "hold" touch swipe-hold row Wi-Fi: tap <x> <y>`},
	} {
		got := strings.Join(touchFormLint(c.script, forms, status, soft), "\n")
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n%s\nwant %s", c.script, got, firstNonEmpty(c.want, "nothing"))
		}
	}
}
