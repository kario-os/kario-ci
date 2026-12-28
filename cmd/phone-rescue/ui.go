package main

import (
	"bytes"
	"embed"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/hal/input"
	"github.com/kario-os/kario/i18n"
)

//go:embed locale
var localeFS embed.FS

// tr translates the screens (locale/zh-Hans.json).
var tr = i18n.New(localeFS)

// consoleLang is the language the screens are drawn in: the user's, else
// English. The Chinese languages need their glyphs (fontFile) loaded, and
// fall back to English where they do not load (newTerm).
func consoleLang(tag string) string {
	if l := i18n.Canonical(tag); l != "" {
		return l
	}
	return i18n.English
}

func chinese(lang string) bool { return strings.HasPrefix(lang, "zh") }

// The keys, by what they do: a keypad's, a keyboard's, and the side keys
// of a phone with neither (the volume keys move, the power key selects).
var (
	keysUp       = []int{103, 115}              // KEY_UP, KEY_VOLUMEUP
	keysDown     = []int{108, 114}              // KEY_DOWN, KEY_VOLUMEDOWN
	keysOK       = []int{28, 96, 352, 353, 116} // KEY_ENTER, KEY_KPENTER, KEY_OK, KEY_SELECT, KEY_POWER
	keysBack     = []int{1, 14, 158}            // KEY_ESC, KEY_BACKSPACE, KEY_BACK
	keysPageUp   = []int{104, 105}              // KEY_PAGEUP, KEY_LEFT
	keysPageDown = []int{109, 106}              // KEY_PAGEDOWN, KEY_RIGHT
)

func allKeys() []int {
	var out []int
	for _, ks := range [][]int{keysUp, keysDown, keysOK, keysBack, keysPageUp, keysPageDown} {
		out = append(out, ks...)
	}
	return out
}

func is(code int, ks []int) bool {
	for _, k := range ks {
		if k == code {
			return true
		}
	}
	return false
}

// An item is a screen's choice: its id goes to stdout.
type item struct{ id, label string }

type screen struct {
	id    string
	title string
	body  []string
	items []item
	// sel is the item selected first.
	sel int
	// back: the back key leaves the screen ("back").
	back bool
	// text: a text to scroll through instead of items.
	text []string
	// starting: drawn while the phone starts (slot-abl's data check), not
	// in rescue mode: the console's blanking is left as it is.
	starting bool
}

func uiMain(args []string) int {
	fl := flag.NewFlagSet("ui", flag.ExitOnError)
	lang := fl.String("lang", "", "the user's language (the persistent area's copy); Chinese in English where its glyphs do not load")
	tty := fl.String("tty", "/dev/tty1", "the VT the screen is drawn on")
	idle := fl.Duration("idle", 0, "how long to wait for a key (0: for ever); then \"idle\"")
	_ = fl.Parse(args)
	if fl.NArg() == 0 {
		usage()
	}
	out, err := os.OpenFile(*tty, os.O_WRONLY, 0)
	if err != nil {
		logf("no screen: %v", err)
		out = nil
	}
	t, drawn := newTerm(out, consoleLang(*lang))
	i18n.SetLang(drawn)
	s, busy, err := screenFor(fl.Arg(0), fl.Args()[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-rescue:", err)
		return 2
	}
	if busy {
		t.draw(s, 0, 0)
		return 0
	}
	got := run(t, s, *idle)
	fmt.Println(got)
	return 0
}

func screenFor(name string, args []string) (s screen, busy bool, err error) {
	switch name {
	case "main":
		if len(args) == 0 {
			return s, false, fmt.Errorf("main: no reason")
		}
		n := 0
		if len(args) > 1 {
			n, _ = strconv.Atoi(args[1])
		}
		return mainScreen(args[0], n), false, nil
	case "wipe":
		return wipeScreen(), false, nil
	case "bundles":
		if len(args) == 0 {
			return s, false, fmt.Errorf("bundles: no storage named")
		}
		return bundlesScreen(args[0], args[1:]), false, nil
	case "install":
		if len(args) != 1 {
			return s, false, fmt.Errorf("install: one bundle")
		}
		return installScreen(args[0]), false, nil
	case "view":
		if len(args) != 1 {
			return s, false, fmt.Errorf("view: one file")
		}
		return viewScreen(args[0]), false, nil
	case "message":
		if len(args) == 0 {
			return s, false, fmt.Errorf("message: no id")
		}
		return messageScreen(args[0], args[1:]), false, nil
	case "busy":
		if len(args) == 0 {
			return s, false, fmt.Errorf("busy: no id")
		}
		return busyScreen(args[0], args[1:]), true, nil
	}
	return s, false, fmt.Errorf("no screen %q", name)
}

func mainScreen(reason string, n int) screen {
	s := screen{id: "main", title: tr.T("Kario rescue mode")}
	switch reason {
	case "keys":
		s.body = append(s.body, tr.T("The rescue keys were held while the phone started."))
	case "asked":
		s.body = append(s.body, tr.T("The phone was asked to start in rescue mode."))
	case "boots":
		s.body = append(s.body, tr.T("The system did not come up %d times in a row.", n))
	case "verify":
		s.body = append(s.body, tr.T("Neither system slot passes verification."))
	case "nowhere":
		s.body = append(s.body, tr.T("This system does not pass verification, and no other system on the phone is known to work."))
	case "stuck":
		s.body = append(s.body, tr.T("This system does not pass verification, and the phone could not switch to the other system."))
	case "state":
		s.body = append(s.body, tr.T("The state partition does not mount, so neither system slot can be verified."))
	}
	s.body = append(s.body,
		tr.T("Your data is not read here; erasing it is the only change made to it."),
		tr.T("No calls can be made here, not even emergency calls."))
	s.items = []item{
		{"wipe", tr.T("Erase all data (factory reset)")},
		{"install", tr.T("Install an update from USB storage or an SD card")},
		{"logs", tr.T("Show the boot logs")},
		{"save", tr.T("Save the boot logs to USB storage or an SD card")},
		{"reboot", tr.T("Restart")},
		{"poweroff", tr.T("Power off")},
	}
	return s
}

func wipeScreen() screen {
	return screen{id: "wipe", title: tr.T("Erase all data?"), back: true,
		body: []string{
			tr.T("Messages, contacts, photos, apps and settings on this phone are erased. This cannot be undone."),
			tr.T("Where the theft protection is on, the phone then asks for its owner's Kario account."),
		},
		items: []item{{"cancel", tr.T("Cancel")}, {"wipe", tr.T("Erase all data")}}}
}

func bundlesScreen(dir string, files []string) screen {
	s := screen{id: "bundles", title: tr.T("Install an update"), back: true,
		body: []string{tr.T("Updates found on %s:", dir)}}
	for _, f := range files {
		s.items = append(s.items, item{f, f})
	}
	s.items = append(s.items, item{"back", tr.T("Back")})
	return s
}

func installScreen(file string) screen {
	return screen{id: "install", title: tr.T("Install %s?", file), back: true,
		body: []string{
			tr.T("Its signature is checked first; an update signed by anyone else, for another phone or older than the system is refused."),
			tr.T("It goes into the other system slot. Your data stays as it is."),
		},
		items: []item{{"cancel", tr.T("Cancel")}, {"install", tr.T("Install")}}}
}

// maxView is how much of a text the view reads: the end of a longer one.
const maxView = 4 << 20

func viewScreen(file string) screen {
	s := screen{id: "view", title: tr.T("Boot logs"), back: true}
	raw, err := readTail(file, maxView)
	if err != nil {
		s.text = []string{err.Error()}
		return s
	}
	s.text = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	return s
}

func readTail(file string, max int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > max {
		if _, err := f.Seek(fi.Size()-max, io.SeekStart); err != nil {
			return nil, err
		}
	}
	return io.ReadAll(io.LimitReader(f, max))
}

func messageScreen(id string, args []string) screen {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	s := screen{id: "message " + id, back: true, items: []item{{"ok", tr.T("OK")}}}
	switch id {
	case "wiped":
		s.title, s.body = tr.T("All data erased"), []string{tr.T("The phone restarts and sets itself up as new.")}
	case "wipe-failed":
		s.title, s.body = tr.T("Erasing did not finish"), []string{tr.T("It is tried again at the next start."), arg(0)}
	case "not-wiped":
		s.title, s.body = tr.T("The data was not erased"), []string{tr.T("It is not tried again at the next start."), arg(0)}
	case "no-persist":
		s.title, s.body = tr.T("The data was not erased"),
			[]string{tr.T("The phone's storage has lost the folder that keeps its theft protection. Erasing without it would turn the theft protection off, so nothing was erased."), arg(0)}
	case "no-storage":
		s.title, s.body = tr.T("No USB storage or SD card"), []string{tr.T("Plug in a USB stick or put in an SD card with a FAT or exFAT file system, then try again.")}
	case "no-bundles":
		s.title, s.body = tr.T("No update found"), []string{tr.T("There is no .raucb file at the top of %s.", arg(0))}
	case "no-installer":
		s.title, s.body = tr.T("Updates cannot be installed here"), []string{tr.T("This phone's rescue mode has no installer.")}
	case "no-state":
		s.title, s.body = tr.T("The state partition does not mount"),
			[]string{tr.T("Erasing all data and installing an update both need it, so neither can be done here."), arg(0)}
	case "installed":
		s.title, s.body = tr.T("Update installed"), []string{tr.T("The phone starts it at the next restart.")}
	case "install-failed":
		s.title, s.body = tr.T("The update was not installed"), []string{arg(0)}
	case "saved":
		s.title, s.body = tr.T("Boot logs saved"), []string{tr.T("In %s on %s.", arg(0), arg(1))}
	case "save-failed":
		s.title, s.body = tr.T("The boot logs were not saved"), []string{arg(0)}
	default:
		s.title = id
	}
	return s
}

func busyScreen(id string, args []string) screen {
	arg := ""
	if len(args) > 0 {
		arg = args[0]
	}
	s := screen{id: "busy " + id}
	dontOff := tr.T("Do not turn the phone off.")
	switch id {
	case "wiping":
		s.title, s.body = tr.T("Erasing all data..."), []string{dontOff}
	case "installing":
		s.title, s.body = tr.T("Installing %s...", arg), []string{tr.T("This takes a few minutes."), dontOff}
	case "looking":
		s.title = tr.T("Looking for USB storage or an SD card...")
	case "saving":
		s.title = tr.T("Saving the boot logs...")
	case "checking":
		s.title, s.body = tr.T("Checking the phone's storage..."),
			[]string{tr.T("The phone did not switch off properly. This can take a few minutes."), dontOff}
		s.starting = true
	case "reboot":
		s.title = tr.T("Restarting...")
	case "poweroff":
		s.title = tr.T("Powering off...")
	default:
		s.title = id
	}
	return s
}

// A term is the VT the screens are drawn on (none in the tests: only the
// kernel log).
type term struct {
	out        io.Writer
	cols, rows int
	// glyphs: the Chinese glyphs are loaded (draw writes their aliases).
	glyphs glyphs
}

// winsize stands in for the VT's size in the tests.
var winsize = func(f *os.File) (cols, rows int, ok bool) {
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 {
		return 0, 0, false
	}
	return int(ws.Col), int(ws.Row), true
}

// newTerm is the VT f in the font lang needs, and the language the screens
// are drawn in: a Chinese language in its glyphs, or in English where they
// do not load; the others in the console font.
func newTerm(f *os.File, lang string) (*term, string) {
	t := &term{cols: 80, rows: 25}
	if f == nil {
		if chinese(lang) {
			lang = i18n.English
		}
		return t, lang
	}
	t.out = f
	takeOver(f)
	cols, rows, ok := winsize(f)
	if ok {
		t.cols, t.rows = cols, rows
	}
	if chinese(lang) {
		g, err := loadFont(f, fontFile)
		if err != nil {
			logf("no Chinese glyphs (%v): drawn in English", err)
			lang = i18n.English
		}
		t.glyphs = g
	}
	// A phone's panel in the 8x16 font has letters about a millimetre
	// tall: the kernel's large font where it has one.
	if t.glyphs != nil || (ok && t.cols > 100 && bigFont(f)) {
		if cols, rows, ok := winsize(f); ok {
			t.cols, t.rows = cols, rows
		}
	}
	return t, lang
}

// takeOverWait bounds the wait for fbcon to take the VT over.
var takeOverWait = 2 * time.Second

// takeOver draws a character on the VT and erases it, then waits until the
// VT answers font operations. With CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER
// the VT stays on the dummy console, which has none (ENOSYS), until it is
// asked to draw a character other than the blank (dummycon_putcs; escape
// sequences never are), and fbcon takes over in a work item after that.
func takeOver(f *os.File) {
	_, _ = io.WriteString(f, escTakeOver)
	for end := time.Now().Add(takeOverWait); ; {
		op := consoleFontOp{op: kdFontOpGet, width: 32, height: fontRows}
		if ioctl(f.Fd(), kdFontOp, unsafe.Pointer(&op)) != unix.ENOSYS || time.Now().After(end) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// bigFont sets the VT's font to the kernel's Terminus 16x32
// (CONFIG_FONT_TER16x32, phone-console.cfg): KDFONTOP's
// KD_FONT_OP_SET_DEFAULT with the font's name.
func bigFont(f *os.File) bool {
	name := []byte("TER16x32\x00")
	op := consoleFontOp{op: kdFontOpSetDefault, data: &name[0]}
	return ioctl(f.Fd(), kdFontOp, unsafe.Pointer(&op)) == nil
}

const (
	escClear     = "\x1b[H\x1b[2J"
	escReverse   = "\x1b[7m"
	escPlain     = "\x1b[0m"
	escCursorOff = "\x1b[?25l"
	// The cursor hidden; the console blanked (the panel off) after a minute
	// without a key.
	escSetup = escCursorOff + "\x1b[9;1]"
	// A dot drawn and erased in one write (takeOver).
	escTakeOver = escCursorOff + ".\r\x1b[K"
)

// draw puts the screen on the VT and its gist in the kernel log; top is
// the first line of a text shown.
func (t *term) draw(s screen, sel, top int) {
	var b bytes.Buffer
	setup := escSetup
	if s.starting {
		setup = escCursorOff
	}
	b.WriteString(setup + escClear)
	// A line break after the last row would scroll the title off a screen
	// the lines fill.
	first := true
	line := func(text string, reverse bool) {
		if !first {
			b.WriteString("\r\n")
		}
		first = false
		text = fit(text, t.cols)
		if reverse {
			b.WriteString(escReverse + text + strings.Repeat(" ", t.cols-utf8.RuneCountInString(text)) + escPlain)
		} else {
			b.WriteString(text)
		}
	}
	for _, l := range wrap(s.title, t.cols-1) {
		line(" "+l, true)
	}
	line("", false)
	for _, p := range s.body {
		for _, l := range wrap(p, t.cols-2) {
			line(" "+l, false)
		}
	}
	if len(s.body) > 0 {
		line("", false)
	}
	for i, it := range s.items {
		for j, l := range wrap(it.label, t.cols-3) {
			mark := "   "
			if j == 0 && i == sel {
				mark = " > "
			}
			line(mark+l, i == sel)
		}
	}
	if s.text != nil {
		lines := t.textLines(s)
		for _, l := range lines[top:min(len(lines), top+t.textRows())] {
			line(l, false)
		}
		line("", false)
		line(" "+tr.T("Lines %d-%d of %d. Up, Down: scroll. Back: return.", top+1, min(len(lines), top+t.textRows()), len(lines)), false)
	} else if len(s.items) > 0 {
		line("", false)
		hint := tr.T("Up, Down or the volume keys: move. OK or the power key: select.")
		if s.back {
			hint += " " + tr.T("Back: return.")
		}
		for _, l := range wrap(hint, t.cols-2) {
			line(" "+l, false)
		}
	}
	if t.out != nil {
		if t.glyphs != nil {
			_, _ = io.WriteString(t.out, t.glyphs.vt(b.String()))
		} else {
			_, _ = t.out.Write(b.Bytes())
		}
	}
	var ids []string
	for _, it := range s.items {
		ids = append(ids, it.id)
	}
	what := ""
	if len(s.items) > 0 {
		what = fmt.Sprintf(", selected %s (%s)", s.items[sel].id, strings.Join(ids, " "))
	} else if s.text != nil {
		what = fmt.Sprintf(", line %d of %d", top+1, len(t.textLines(s)))
	}
	logf("screen %s%s: %s", s.id, what, s.title)
}

// textRows is how many lines of a text fit under its title.
func (t *term) textRows() int { return max(1, t.rows-4) }

func (t *term) textLines(s screen) []string {
	var out []string
	for _, l := range s.text {
		l = printable(l)
		if l == "" {
			out = append(out, "")
		}
		for l != "" {
			n := min(len([]rune(l)), t.cols)
			out = append(out, string([]rune(l)[:n]))
			l = string([]rune(l)[n:])
		}
	}
	return out
}

// printable: tabs as spaces, the rest of the control characters (a log's
// escapes) as '?', so a text cannot move the cursor or change the VT.
func printable(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == utf8.RuneError {
			return '?'
		}
		return r
	}, s)
}

// fit cuts a line to the width.
func fit(s string, cols int) string {
	s = printable(s)
	if utf8.RuneCountInString(s) <= cols {
		return s
	}
	return string([]rune(s)[:cols])
}

// wrap breaks a paragraph into lines of at most cols runes, at spaces and
// beside Chinese characters where it can.
func wrap(p string, cols int) []string {
	cols = max(cols, 8)
	var out []string
	cur := ""
	for _, u := range units(printable(p)) {
		w := u.text
		for utf8.RuneCountInString(w) > cols {
			if cur != "" {
				out = append(out, cur)
				cur = ""
			}
			out = append(out, string([]rune(w)[:cols]))
			w = string([]rune(w)[cols:])
		}
		sep := ""
		if u.space {
			sep = " "
		}
		switch {
		case cur == "":
			cur = w
		case utf8.RuneCountInString(cur)+len(sep)+utf8.RuneCountInString(w) <= cols:
			cur += sep + w
		default:
			out = append(out, cur)
			cur = w
		}
	}
	if cur != "" || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}

// A unit is what wrap keeps on one line: a word, or a Chinese character
// with the punctuation that stays beside it; space: a space came before it.
type unit struct {
	text  string
	space bool
}

func units(p string) []unit {
	var out []unit
	for i, w := range strings.Fields(p) {
		rs := []rune(w)
		from := 0
		for j := 1; j <= len(rs); j++ {
			if j < len(rs) && !breaks(rs[j-1], rs[j]) {
				continue
			}
			out = append(out, unit{string(rs[from:j]), i > 0 && from == 0})
			from = j
		}
	}
	return out
}

// breaks says whether a line may break between a and b with no space
// between them: beside a Chinese character, not before closing punctuation,
// after opening nor inside a doubled dash or ellipsis.
func breaks(a, b rune) bool {
	return (cjk(a) || cjk(b)) && !strings.ContainsRune(closing, b) && !strings.ContainsRune(opening, a) &&
		!(a == b && strings.ContainsRune(doubled, a))
}

// rescan is how often devices plugged in meanwhile (a USB keyboard) are
// looked for.
const rescan = time.Second

// run draws the screen and moves through it with the keys until one is
// chosen. A key down when the screen came (the chord that started rescue
// mode, the key that chose on the screen before) counts only once it has
// gone up.
func run(t *term, s screen, idle time.Duration) string {
	d := newDevices()
	defer d.close()
	codes := allKeys()
	d.add(nodesWith(codes))
	stale := map[int]bool{}
	for _, c := range codes {
		if d.down(c) {
			stale[c] = true
		}
	}
	sel, top := min(s.sel, max(0, len(s.items)-1)), 0
	t.draw(s, sel, top)
	tick := time.NewTicker(rescan)
	defer tick.Stop()
	var timeout <-chan time.Time
	if idle > 0 {
		timer := time.NewTimer(idle)
		defer timer.Stop()
		timeout = timer.C
	}
	for {
		var k input.Key
		select {
		case k = <-d.keys:
		case <-tick.C:
			d.add(nodesWith(codes))
			continue
		case <-timeout:
			logf("screen %s: no key for %v", s.id, idle)
			return "idle"
		}
		if !k.Down {
			delete(stale, k.Code)
			continue
		}
		if stale[k.Code] {
			continue
		}
		if s.text != nil {
			n, page := len(t.textLines(s)), t.textRows()
			last := max(0, n-page)
			switch {
			case is(k.Code, keysUp):
				top = max(0, top-1)
			case is(k.Code, keysDown):
				top = min(last, top+1)
			case is(k.Code, keysPageUp):
				top = max(0, top-page)
			case is(k.Code, keysPageDown):
				top = min(last, top+page)
			case is(k.Code, keysBack), is(k.Code, keysOK):
				return "back"
			default:
				continue
			}
			t.draw(s, sel, top)
			continue
		}
		switch {
		case is(k.Code, keysUp) && len(s.items) > 0:
			sel = max(0, sel-1)
		case is(k.Code, keysDown) && len(s.items) > 0:
			sel = min(len(s.items)-1, sel+1)
		case is(k.Code, keysOK) && len(s.items) > 0:
			logf("screen %s: chose %s", s.id, s.items[sel].id)
			return s.items[sel].id
		case is(k.Code, keysBack) && s.back:
			logf("screen %s: back", s.id)
			return "back"
		default:
			continue
		}
		t.draw(s, sel, top)
	}
}
