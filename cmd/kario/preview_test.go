package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
)

// levelPreviews shows the platform level a page is evaluated on, read as
// kario.platform and as KarioUI's platform.
const levelPreviews = `import * as kario from "kario";
import { Text, page, platform, preview } from "@kario/ui";

preview("level", page("level", () => ({ title: "Level", body: [Text("level " + kario.platform + " " + platform)] })));
`

// The previews are evaluated with their sample state, without the app
// starting: the template's two states give two different pages. They are
// on the SDK's platform level, as kario test's launches are.
func TestPreviewEval(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	out := t.TempDir()
	app := filepath.Join(out, "app")
	if _, err := build(dir, buildOptions{out: app, quiet: true}); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(out, "preview.mjs")
	if err := bundlePreviews(dir, bundle); err != nil {
		t.Fatal(err)
	}
	rt := filepath.Join(out, "rt")
	if err := writeNode(rt); err != nil {
		t.Fatal(err)
	}
	screens, err := evalPreviews(n, rt, bundle, app, "es")
	if err != nil {
		t.Fatal(err)
	}
	text := func(s *ui.Screen) string {
		var b strings.Builder
		for _, nd := range s.Body {
			b.WriteString(nd.Text + nd.Title + "|")
		}
		return b.String()
	}
	if len(screens) != 2 || screens[0].Name != "new" || screens[1].Name != "tapped" || screens[0].Screen.ID != "main" ||
		!strings.Contains(text(screens[1].Screen), "42") || text(screens[0].Screen) == text(screens[1].Screen) || screens[0].Screen.Right != "reset" {
		t.Fatalf("%+v", screens)
	}
	if main, _ := os.ReadFile(filepath.Join(app, "main.js")); strings.Contains(string(main), "renderPreviews") || strings.Contains(string(main), "tapped") {
		t.Fatal("the app's own build carries its previews")
	}

	replace(t, dir, "src/previews.ts", `count.set(42) }`, `count.set(42), largeText: true }`)
	if err := bundlePreviews(dir, bundle); err != nil {
		t.Fatal(err)
	}
	if screens, err = evalPreviews(n, rt, bundle, app, "en"); err != nil || len(screens) != 2 || screens[0].LargeText || !screens[1].LargeText {
		t.Fatalf("large text: %v %+v", err, screens)
	}

	replace(t, dir, "src/previews.ts", `count.set(42)`, `{ throw new Error("no sample") }`)
	if err := bundlePreviews(dir, bundle); err != nil {
		t.Fatal(err)
	}
	if _, err := evalPreviews(n, rt, bundle, app, "en"); err == nil || !strings.Contains(err.Error(), `preview "tapped"`) || !strings.Contains(err.Error(), "no sample") {
		t.Fatalf("a preview that throws: %v", err)
	}

	writeWhole(t, dir, "src/previews.ts", levelPreviews)
	if err := bundlePreviews(dir, bundle); err != nil {
		t.Fatal(err)
	}
	if screens, err = evalPreviews(n, rt, bundle, app, "en"); err != nil || len(screens) != 1 {
		t.Fatalf("the level's preview: %v %+v", err, screens)
	}
	level := strconv.Itoa(ui.PlatformLevel)
	if got, want := text(screens[0].Screen), "level "+level+" "+level+"|"; got != want {
		t.Fatalf("the previews' platform level: %q, want %q", got, want)
	}
	_ = os.Remove(filepath.Join(dir, "src", "previews.ts"))
	if err := bundlePreviews(dir, bundle); err == nil || !strings.Contains(err.Error(), "no src/previews.ts") {
		t.Fatalf("no previews: %v", err)
	}
	if got := strings.Join(slugs([]string{"three notes", "three notes", "", "a/b"}), " "); got != "three-notes three-notes-2 preview a-b" {
		t.Fatalf("slugs %q", got)
	}
}

var staged struct {
	once       sync.Once
	dir, shell string
	err        string
}

func TestMain(m *testing.M) {
	code := m.Run()
	for _, d := range []string{staged.dir, tutorialKario.dir} {
		if d != "" {
			_ = os.RemoveAll(d)
		}
	}
	os.Exit(code)
}

// stagedShell is phone-shell built from this tree, in a prefix whose
// services, apps and data are make build's (build/usr); with phone-paint.
// Skipped without either, or when one is older than its sources.
func stagedShell(t *testing.T) (shell, paint string) {
	t.Helper()
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	usr := prebuilt.Prefix(t)
	paint = prebuilt.Paint(t)
	staged.once.Do(func() {
		dir, err := os.MkdirTemp("", "kario-staged-")
		if err != nil {
			staged.err = err.Error()
			return
		}
		staged.dir = dir
		bin := filepath.Join(dir, "bin")
		if msg, err := exec.Command("go", "build", "-o", filepath.Join(bin, "phone-shell"), filepath.Join(root, "cmd", "phone-shell")).CombinedOutput(); err != nil {
			staged.err = string(msg)
			return
		}
		entries, _ := os.ReadDir(filepath.Join(usr, "bin"))
		for _, e := range entries {
			if e.Name() != "phone-shell" {
				_ = os.Symlink(filepath.Join(usr, "bin", e.Name()), filepath.Join(bin, e.Name()))
			}
		}
		for _, d := range []string{"lib", "share"} {
			_ = os.Symlink(filepath.Join(usr, d), filepath.Join(dir, d))
		}
		staged.shell = filepath.Join(bin, "phone-shell")
	})
	if staged.err != "" {
		t.Fatalf("building phone-shell: %s", staged.err)
	}
	return staged.shell, paint
}

func decodePNG(t *testing.T, file string) image.Image {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return img
}

// A target asked for twice is drawn once.
func TestPreviewTargets(t *testing.T) {
	ts, err := previewTargets(previewOptions{devices: []string{"bar-t9", "communicator", "bar-t9"}, skus: []string{"qemu-t9", "qemu-t9"}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range ts {
		names = append(names, x.name)
	}
	if strings.Join(names, " ") != "bar-t9 communicator qemu-t9" {
		t.Fatalf("targets %q", names)
	}
}

// badDirName says why a directory name would not do on Windows, macOS or
// Linux, or in a shell; "" when it does.
func badDirName(n string) string {
	base, _, _ := strings.Cut(strings.ToLower(n), ".")
	devices := []string{"con", "prn", "aux", "nul", "conin$", "conout$", "com¹", "com²", "com³", "lpt¹", "lpt²", "lpt³"}
	for i := range 10 {
		devices = append(devices, fmt.Sprintf("com%d", i), fmt.Sprintf("lpt%d", i))
	}
	switch {
	case n == "" || n == "." || n == "..":
		return "not a name"
	case strings.ContainsAny(n, `<>:"/\|?*`) || strings.ContainsFunc(n, unicode.IsControl):
		return "a character Windows refuses"
	case strings.HasSuffix(n, ".") || strings.HasSuffix(n, " "):
		return "Windows drops a final dot or space"
	case slices.Contains(devices, strings.TrimRight(base, " ")):
		return "a Windows device's name"
	case strings.Trim(n, "abcdefghijklmnopqrstuvwxyz0123456789._-") != "":
		return "a character a shell or a case-insensitive file system may take otherwise"
	}
	return ""
}

// Each target's pictures go into a directory every system takes, one of its
// own however the targets are written; a form factor's or a SKU's keeps its
// name, and one with its own screen reads as it.
func TestTargetDir(t *testing.T) {
	skus, err := loadSKUs()
	if err != nil {
		t.Fatal(err)
	}
	var plain []string
	for _, d := range shell.Devices {
		plain = append(plain, d.ID)
	}
	for _, s := range skus {
		plain = append(plain, s.ID)
	}
	for _, p := range plain {
		if got := targetDir(p); got != p {
			t.Errorf("targetDir(%q) = %q, want it as it is", p, got)
		}
	}
	for spec, want := range map[string]string{
		"bar-t9:1080x2180@4.5": "bar-t9_1080x2180_4.5",
		"bar-t9:1080x2180":     "bar-t9_1080x2180",
		"communicator@2":       "communicator_2",
		"bar-t9-1080x2180-4.5": "bar-t9-1080x2180-4.5",
		"con":                  "_con",
		"bar-t9:1x1/../../..":  "_bar-t9_3a1x1_2f_2e_2e_2f_2e_2e_2f_2e_2e",
	} {
		if got := targetDir(spec); got != want {
			t.Errorf("targetDir(%q) = %q, want %q", spec, got, want)
		}
	}
	specs := slices.Concat(plain, []string{
		"bar-t9:1080x2180@4.5", "bar-t9:1080x2180@4.50", "bar-t9:01080x2180@4.5", "bar-t9:1080x2180@4.", "bar-t9:1080x2180@4",
		"bar-t9_1080x2180_4.5", "_bar-t9_3a1080x2180_404.5", "bar-t9:1080x2180_4.5", "bar-t9_1080x2180@4.5",
		"bar-t9@4.5", "bar-t9@4", "bar-t9:4", "bar-t9@1080x2180", "bar-t9:1080x2180:4.5", "bar-t9@4.5:1080x2180",
		"Bar-T9", "BAR-T9:1080X2180@4.5", "con", "CON", "con.json", "nul:1x1", "com1", "lpt9.x", "aux@2",
		"", ".", "..", "a.", ".a", "a..b", "-a", "a-", " a", "a ", "a b", "_", "__", "_5f", "_2e",
		"bar-t9:1x1/../../..", `bar-t9:1x1\..\..`, "a<b>c", `a"b`, "a|b", "a?b", "a*b", "a\x00b", "a\tb", "café", "com¹",
	})
	alphabet := []rune("abx019-._:@_/\\<>\"|?* \x00Aé")
	r := rand.New(rand.NewPCG(1, 2))
	for range 50000 {
		s := make([]rune, r.IntN(9))
		for i := range s {
			s[i] = alphabet[r.IntN(len(alphabet))]
		}
		specs = append(specs, string(s))
	}
	out := filepath.Join(t.TempDir(), "preview")
	seen := map[string]string{}
	for _, s := range specs {
		d := targetDir(s)
		if why := badDirName(d); why != "" {
			t.Errorf("targetDir(%q) = %q: %s", s, d, why)
		}
		if p := filepath.Join(out, d); filepath.Dir(p) != out {
			t.Errorf("targetDir(%q) = %q, outside %s", s, p, out)
		}
		if o, ok := seen[strings.ToLower(d)]; ok && o != s {
			t.Errorf("targetDir(%q) = targetDir(%q) = %q", o, s, d)
		}
		seen[strings.ToLower(d)] = s
	}
}

// kario preview draws each preview on each form factor and SKU asked for:
// pictures of the form factor's size (or its own screen's), not blank,
// different for different states and for Large text; listed target by
// target, as asked for, though the targets draw at once; each target's in
// its directory, whose name every system takes.
func TestPreviewImages(t *testing.T) {
	n := node(t)
	shell, paint := stagedShell(t)
	dir := newTestProject(t)
	replace(t, dir, "src/previews.ts", `preview("tapped"`, `preview("big", Main, { state: () => count.set(42), largeText: true });
preview("tapped"`)
	const screen = "bar-t9:240x320@1"
	images, err := previewApp(dir, previewOptions{shell: shell, gui: paint, node: n, devices: []string{"bar-t9", screen}, skus: []string{"qemu-qwerty"}})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, im := range images {
		order = append(order, im.Target+"/"+im.Name)
	}
	if strings.Join(order, " ") != "bar-t9/new bar-t9/big bar-t9/tapped "+screen+"/new "+screen+"/big "+screen+"/tapped qemu-qwerty/new qemu-qwerty/big qemu-qwerty/tapped" {
		t.Fatalf("pictures %q", order)
	}
	byKey := map[string]image.Image{}
	for _, im := range images {
		in := map[string]string{"bar-t9": "bar-t9", screen: "bar-t9_240x320_1", "qemu-qwerty": "qemu-qwerty"}[im.Target]
		if want := filepath.Join(dir, ".kario", "preview", in, slugs([]string{im.Name})[0]+".png"); im.File != want {
			t.Errorf("%s/%s: %s, want %s", im.Target, im.Name, im.File, want)
		}
		pic := decodePNG(t, im.File)
		b := pic.Bounds()
		want := map[string][2]int{"bar-t9": {480, 640}, screen: {240, 320}, "qemu-qwerty": {640, 480}}[im.Target]
		if b.Dx() != want[0] || b.Dy() != want[1] || im.Width != want[0] || im.Height != want[1] {
			t.Errorf("%s/%s: %v, want %v", im.Target, im.Name, b, want)
		}
		colours := map[[3]uint32]bool{}
		for y := b.Min.Y; y < b.Max.Y; y += 7 {
			for x := b.Min.X; x < b.Max.X; x += 7 {
				r, g, bl, _ := pic.At(x, y).RGBA()
				colours[[3]uint32{r >> 8, g >> 8, bl >> 8}] = true
			}
		}
		if len(colours) < 3 {
			t.Errorf("%s/%s: a blank picture (%d colours)", im.Target, im.Name, len(colours))
		}
		byKey[im.Target+"/"+im.Name] = pic
	}
	differ := func(a, b image.Image) int {
		diff := 0
		for y := 0; y < a.Bounds().Dy(); y++ {
			for x := 0; x < a.Bounds().Dx(); x++ {
				if a.At(x, y) != b.At(x, y) {
					diff++
				}
			}
		}
		return diff
	}
	for _, target := range []string{"bar-t9", screen, "qemu-qwerty"} {
		a, b, big := byKey[target+"/new"], byKey[target+"/tapped"], byKey[target+"/big"]
		if a == nil || b == nil || big == nil {
			t.Fatalf("%s: %v", target, byKey)
		}
		if d := differ(a, b); d < 50 {
			t.Errorf("%s: the two states differ in %d pixels", target, d)
		}
		if d := differ(b, big); d < 50 {
			t.Errorf("%s: Large text differs in %d pixels", target, d)
		}
	}
}
