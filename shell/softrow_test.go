package shell

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/ui"
)

// rowText is a row softRow laid out, as a text snapshot shows it.
func rowText(w int, keys [3]softKey) string {
	can := cv.New(w, 1, stBase)
	for _, k := range keys {
		can.Text(k.x, 0, k.text, stBase, cv.StringWidth(k.text))
	}
	return strings.TrimSuffix(can.Plain(), "\n")
}

// The soft keys share the text UI's bottom row by what fits: the left
// whole, the centre in the middle and the right at the edge while they
// fit, else each with at least half of what the left leaves.
func TestSoftRow(t *testing.T) {
	for _, c := range []struct {
		w                   int
		left, center, right string
		want                string
	}{
		{40, "Tab Opciones", "⏎Menú", "F2Contactos", " Tab Opciones    ⏎Menú      F2Contactos"},
		{40, "Tab\u9009\u9879", "⏎\u64a4\u9500\u8fd9\u6b21\u5bfc\u5165", "", " Tab\u9009\u9879     ⏎\u64a4\u9500\u8fd9\u6b21\u5bfc\u5165"},
		{36, "Tab Desbloquear", "", "", " Tab Desbloquear"},
		// A long centre key moves towards the left one before it is cut.
		{36, "Tab Options", "⏎Copy e-mail address", "", " Tab Options ⏎Copy e-mail address"},
		{36, "Tab Options", "⏎Turn off, keep its contacts", "", " Tab Options ⏎Turn off, keep its c…"},
		{36, "Tab Options", "", "F2Receive over the hotspot", " Tab Options F2Receive over the ho…"},
		// Too wide together: the narrower whole, the other cut to the rest.
		{36, "Tab Options", "⏎Send", "F2Remove the pictures", " Tab Options ⏎Send F2Remove the pi…"},
		// Both wider than half: half each, the centre the odd cell.
		{36, "Tab Options", "⏎Agree and make the account", "F2Receive over the hotspot", " Tab Options ⏎Agree and… F2Receive…"},
	} {
		if got := rowText(c.w, softRow(c.w, c.left, c.center, c.right)); got != c.want {
			t.Errorf("%d cells, %q %q %q:\n got %q\nwant %q", c.w, c.left, c.center, c.right, got, c.want)
		}
	}
}

// The text UI's soft keys on its narrowest screen in Spanish: the left
// whole ("Tab Opciones" was cut to "Tab Opci"), the page's centre and
// right keys beside it; with the keys locked, only Unlock, whole.
func TestTextSoftKeysWhole(t *testing.T) {
	t.Setenv("PHONE_LANG", "")
	i18n.SetLang("es")
	t.Cleanup(func() { i18n.SetLang(i18n.DefaultLang) })
	c := &Core{}
	c.cfg.W, c.cfg.H = MinTextW, MinTextH
	v := newView(ui.Screen{ID: "idle", Center: "menu", Right: "contacts",
		Actions: []ui.Action{{ID: "menu", Label: "Menú"}, {ID: "contacts", Label: "Contactos"}}})
	row := func() string {
		can := cv.New(c.cfg.W, c.cfg.H, stBase)
		c.drawSoftkeys(can, nil, v)
		return strings.Split(can.Plain(), "\n")[c.cfg.H-1]
	}
	if got, want := row(), " Tab Opciones  ⏎Menú    F2Contactos"; got != want {
		t.Errorf("soft keys %q, want %q", got, want)
	}
	c.keylock = true
	if got, want := row(), " Tab Desbloquear"; got != want {
		t.Errorf("locked, soft keys %q, want %q", got, want)
	}
}

// Labels cut on the text UI's narrowest row beside the left key
// ("<language>: <catalog's directory>: <label>").
var cutInText = []string{
	"en: apps/settings: Agree and make the account",
	"en: apps/settings: Receive over the hotspot",
	"en: apps/settings: Turn off, keep its contacts",
	"en: cts/probe: Fake system screen check",
	"en: examples/imgproc/src: Blur on a worker thread",
	"en: shell: No limit for the rest of today",
	"es: apps/calendar/src: Send the invitation",
	"es: apps/contacts: Copy e-mail address",
	"es: apps/contacts: Undo this import",
	"es: apps/settings: Agree and make the account",
	"es: apps/settings: Move from this phone",
	"es: apps/settings: Receive over the hotspot",
	"es: apps/settings: Send a new code",
	"es: apps/settings: Turn off, keep its contacts",
	"es: apps/settings: Undo this import",
	"es: cts/probe: Crash record check",
	"es: cts/probe: Fake system screen check",
	"es: cts/probe: File reading check",
	"es: cts/probe: Memory limit check",
	"es: cts/probe: Not responding check",
	"es: cts/probe: Save image check",
	"es: cts/probe: Start the checks",
	"es: examples/chat-sample: Show earlier messages",
	"es: examples/imgproc/src: Blur in TypeScript",
	"es: examples/imgproc/src: Blur on a worker thread",
	"es: examples/imgproc/src: Blur with native code",
	"es: examples/pay-sample: Get the SMS code",
	"es: examples/studio-tour/src: Delete every book",
	"es: examples/videofeed: Download and play",
	"es: shell: End downtime for now",
	"es: shell: No limit for the rest of today",
	"es: shell: ⏎ choose   1–9 pick   Esc cancel",
}

// softHints are the hints the Shell's system screens show in place of
// the soft keys (softHint's messages).
func softHints(t *testing.T) []string {
	t.Helper()
	call := regexp.MustCompile(`softHint\(\w+, tr\.T\(("(?:[^"\\]|\\.)*")\)\)`)
	files, _ := filepath.Glob("*.go")
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range call.FindAllSubmatch(src, -1) {
			msg, err := strconv.Unquote(string(m[1]))
			if err != nil {
				t.Fatalf("%s: %s: %v", f, m[1], err)
			}
			if !slices.Contains(out, msg) {
				out = append(out, msg)
			}
		}
	}
	if len(out) < 3 {
		t.Fatalf("soft key hints found: %q", out)
	}
	return out
}

// Every soft key label of the Shell and the apps (scripts/i18n-check.py
// --soft-keys finds them beside each catalog, for phone-paint's
// every_soft_key_label_fits_the_narrowest_screen too), the text UI's
// own left keys and its system screens' hints are shown whole on the
// text UI's narrowest row in every language offered, beside the left key
// with the other key empty; cutInText lists exactly those that are not.
func TestSoftKeyLabelsFitTheNarrowestTextRow(t *testing.T) {
	out, err := exec.Command("python3", "../scripts/i18n-check.py", "--soft-keys", "..").Output()
	if err != nil {
		t.Fatalf("scripts/i18n-check.py --soft-keys: %v", err)
	}
	var found struct {
		Labels []struct {
			Where, Msg string
			Slot       int
			Text       map[string]string
		}
	}
	if err := json.Unmarshal(out, &found); err != nil {
		t.Fatal(err)
	}
	labels := found.Labels
	if len(labels) < 100 {
		t.Fatalf("%d soft key labels found", len(labels))
	}
	cut := map[string]string{}
	shown := func(lang, where, msg, text, got string) {
		if got != text {
			cut[fmt.Sprintf("%s: %s: %s", lang, where, msg)] = fmt.Sprintf("“%s” shows as “%s”", text, got)
		}
	}
	hints := softHints(t)
	for _, l := range i18n.Languages() {
		lt := tr.In(l.ID)
		left := softLeft(lt, false)
		for _, locked := range []bool{false, true} {
			text := softLeft(lt, locked)
			shown(l.ID, "shell", softLeft(tr.In(i18n.English), locked), text, softRow(MinTextW, text, "", "")[0].text)
		}
		for _, h := range hints {
			can := cv.New(MinTextW, 1, stBase)
			softHint(can, lt.T(h))
			shown(l.ID, "shell", h, lt.T(h), strings.TrimSpace(can.Plain()))
		}
		for _, k := range labels {
			text, ok := k.Text[l.ID]
			if !ok {
				t.Fatalf("scripts/i18n-check.py --soft-keys gives no %s for %s: %s", l.ID, k.Where, k.Msg)
			}
			var keyed string
			switch k.Slot {
			case 1:
				keyed, _ = softKeyed(text, "")
				shown(l.ID, k.Where, k.Msg, keyed, softRow(MinTextW, left, keyed, "")[1].text)
			case 2:
				_, keyed = softKeyed("", text)
				shown(l.ID, k.Where, k.Msg, keyed, softRow(MinTextW, left, "", keyed)[2].text)
			}
		}
	}
	var unlisted, fit []string
	for _, name := range slices.Sorted(maps.Keys(cut)) {
		if !slices.Contains(cutInText, name) {
			unlisted = append(unlisted, name+": "+cut[name])
		}
	}
	for _, name := range cutInText {
		if _, ok := cut[name]; !ok {
			fit = append(fit, name)
		}
	}
	if len(unlisted) > 0 || len(fit) > 0 {
		t.Errorf("soft keys on the text UI's %d cells:\ncut, not in cutInText:\n%s\nin cutInText, not cut or not a soft key:\n%s",
			MinTextW, strings.Join(unlisted, "\n"), strings.Join(fit, "\n"))
	}
}
