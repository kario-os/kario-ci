package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/input"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/programs/oemunlockcmd"
)

func TestMain(m *testing.M) {
	i18n.SetLang("en")
	dir, err := os.MkdirTemp("", "phone-rescue")
	if err != nil {
		panic(err)
	}
	kmsg = filepath.Join(dir, "kmsg")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fakeDev is an event device: the keys it reports, the ones down, and its
// events.
type fakeDev struct {
	mu    sync.Mutex
	codes map[int]bool
	held  map[int]bool
	c     chan input.Key
	edges bool // reports edges only: Down never says a key is held
}

func (d *fakeDev) Keys() <-chan input.Key { return d.c }
func (d *fakeDev) Down(code int) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.edges && d.held[code], nil
}
func (d *fakeDev) Close() error { return nil }
func (d *fakeDev) press(code int, down bool) {
	d.mu.Lock()
	d.held[code] = down
	d.mu.Unlock()
	d.c <- input.Key{Code: code, Down: down}
}

// fakeInput puts devices by node in place of the kernel's, from the
// moment each appears (after the given number of looks; 0: there).
func fakeInput(t *testing.T, devs map[string]*fakeDev, after map[string]int) {
	looks := map[string]int{}
	var mu sync.Mutex
	oldWith, oldOpen := withKey, open
	withKey = func(code int) []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for n, d := range devs {
			looks[n]++
			if d.codes[code] && looks[n] > after[n] {
				out = append(out, n)
			}
		}
		return out
	}
	open = func(node string) (source, error) { return devs[node], nil }
	t.Cleanup(func() { withKey, open = oldWith, oldOpen })
}

func newDev(codes ...int) *fakeDev {
	d := &fakeDev{codes: map[int]bool{}, held: map[int]bool{}, c: make(chan input.Key, 16)}
	for _, c := range codes {
		d.codes[c] = true
	}
	return d
}

// fakeClock makes now and sleep a clock of the test's, which sleep moves
// (yielding a moment for the devices' readers).
func fakeClock(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	var mu sync.Mutex
	oldNow, oldSleep := now, sleep
	now = func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	sleep = func(d time.Duration) {
		time.Sleep(time.Millisecond)
		mu.Lock()
		at = at.Add(d)
		mu.Unlock()
	}
	t.Cleanup(func() { now, sleep = oldNow, oldSleep })
}

// logTo has the log lines go to a file of the test's; lines reads them.
func logTo(t *testing.T) func() string {
	f := filepath.Join(t.TempDir(), "kmsg")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := kmsg
	kmsg = f
	t.Cleanup(func() { kmsg = old })
	return func() string {
		raw, _ := os.ReadFile(f)
		return string(raw)
	}
}

const (
	keyPower   = 116
	keyVolDown = 114
	keyUp      = 103
	keyDown    = 108
	keyEnter   = 28
	keyEsc     = 1
)

func TestHeldChordAcrossDevices(t *testing.T) {
	fakeClock(t)
	log := logTo(t)
	pwr, vol := newDev(keyPower), newDev(keyVolDown, 115)
	fakeInput(t, map[string]*fakeDev{"event0": pwr, "event1": vol}, nil)
	pwr.held[keyPower] = true
	vol.held[keyVolDown] = true
	if !held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatalf("the chord held on two devices was not seen:\n%s", log())
	}
	if !strings.Contains(log(), "rescue keys volumedown+power: held") {
		t.Fatalf("log:\n%s", log())
	}
}

func TestHeldOneKeyNotEnough(t *testing.T) {
	fakeClock(t)
	pwr, vol := newDev(keyPower), newDev(keyVolDown)
	fakeInput(t, map[string]*fakeDev{"event0": pwr, "event1": vol}, nil)
	pwr.held[keyPower] = true
	if held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatal("the power key alone was taken for the chord")
	}
}

// A device that comes late (a USB keyboard) is waited for; the window
// starts once it is there.
func TestHeldWaitsForTheDevice(t *testing.T) {
	fakeClock(t)
	kbd := newDev(keyPower, keyVolDown)
	kbd.held[keyPower], kbd.held[keyVolDown] = true, true
	fakeInput(t, map[string]*fakeDev{"event2": kbd}, map[string]int{"event2": 8})
	if !held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatal("the keyboard that came late was not waited for")
	}
}

func TestHeldNoDevice(t *testing.T) {
	fakeClock(t)
	log := logTo(t)
	fakeInput(t, map[string]*fakeDev{"event0": newDev(keyPower)}, nil)
	start := now()
	if held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatal("held without a device reporting volume down")
	}
	if d := now().Sub(start); d < 2*time.Second || d > 3*time.Second {
		t.Fatalf("waited %v, want the 2 s given", d)
	}
	if !strings.Contains(log(), "no device reports volumedown after 2s") {
		t.Fatalf("log:\n%s", log())
	}
}

// A PMIC's keys report edges only: a press during the window counts until
// its release.
func TestHeldEdgesOnly(t *testing.T) {
	fakeClock(t)
	pmic := newDev(keyPower, keyVolDown)
	pmic.edges = true
	fakeInput(t, map[string]*fakeDev{"event0": pmic}, nil)
	pmic.press(keyVolDown, true)
	pmic.press(keyPower, true)
	if !held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatal("presses reported as edges were not seen")
	}
	pmic2 := newDev(keyPower, keyVolDown)
	pmic2.edges = true
	fakeInput(t, map[string]*fakeDev{"event0": pmic2}, nil)
	pmic2.press(keyVolDown, true)
	pmic2.press(keyVolDown, false)
	pmic2.press(keyPower, true)
	if held([]int{keyVolDown, keyPower}, []string{"volumedown", "power"}, 2*time.Second, 500*time.Millisecond) {
		t.Fatal("a key pressed and released counted as held")
	}
}

func TestKeyCode(t *testing.T) {
	for in, want := range map[string]int{"volumedown": 114, "POWER": 116, "352": 352} {
		if got, err := keyCode(in); err != nil || got != want {
			t.Errorf("keyCode(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "nokey", "0", "-3", "768"} {
		if _, err := keyCode(in); err == nil {
			t.Errorf("keyCode(%q) took it", in)
		}
	}
}

// runScreen runs a screen against a keypad whose keys the test presses.
func runScreen(t *testing.T, s screen, idle time.Duration, before func(*fakeDev), keys ...int) (string, *bytes.Buffer) {
	t.Helper()
	pad := newDev(allKeys()...)
	if before != nil {
		before(pad)
	}
	fakeInput(t, map[string]*fakeDev{"event0": pad}, nil)
	var out bytes.Buffer
	term := &term{out: &out, cols: 40, rows: 12}
	done := make(chan string, 1)
	go func() { done <- run(term, s, idle) }()
	for _, k := range keys {
		time.Sleep(5 * time.Millisecond)
		up := k < 0
		if up {
			k = -k
		}
		pad.press(k, !up)
	}
	select {
	case got := <-done:
		return got, &out
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: no choice after the keys %v", s.id, keys)
	}
	return "", nil
}

func TestMainScreenChoose(t *testing.T) {
	log := logTo(t)
	got, _ := runScreen(t, mainScreen("keys", 0), 0, nil, keyDown, -keyDown, keyDown, -keyDown, keyEnter)
	if got != "logs" {
		t.Fatalf("down, down, OK chose %q, want logs", got)
	}
	l := log()
	for _, want := range []string{
		"screen main, selected wipe (wipe install logs save reboot poweroff): Kario rescue mode",
		"screen main, selected logs ",
		"screen main: chose logs",
	} {
		if !strings.Contains(l, want) {
			t.Errorf("log lacks %q:\n%s", want, l)
		}
	}
}

// The volume keys move and the power key selects, as on a phone with
// side keys only; the chord that started rescue mode, still held when
// the screen comes, chooses nothing until it is let go and pressed again.
func TestSideKeysAndTheChordStillHeld(t *testing.T) {
	logTo(t)
	hold := func(d *fakeDev) { d.held[keyPower], d.held[keyVolDown] = true, true }
	got, _ := runScreen(t, mainScreen("keys", 0), 0, hold,
		keyPower, keyVolDown, -keyVolDown, -keyPower, keyVolDown, -keyVolDown, 115, -115, 115, keyPower)
	if got != "wipe" {
		t.Fatalf("got %q, want wipe (the held power key ignored, down one, up two, then power)", got)
	}
	got, _ = runScreen(t, mainScreen("keys", 0), 0, hold, keyPower, keyVolDown, -keyPower, keyPower)
	if got != "wipe" {
		t.Fatalf("got %q: the power key pressed again after its release must choose", got)
	}
}

func TestMainHasNoBack(t *testing.T) {
	logTo(t)
	got, _ := runScreen(t, mainScreen("verify", 0), 0, nil, keyEsc, -keyEsc, 158, keyDown, keyEnter)
	if got != "install" {
		t.Fatalf("got %q: the back key must not leave the main screen", got)
	}
}

func TestMainSaysWhy(t *testing.T) {
	for reason, want := range map[string]string{
		"keys":    "The rescue keys were held while the phone started.",
		"asked":   "The phone was asked to start in rescue mode.",
		"boots":   "The system did not come up 3 times in a row.",
		"verify":  "Neither system slot passes verification.",
		"nowhere": "This system does not pass verification, and no other system on the phone is known to work.",
		"stuck":   "This system does not pass verification, and the phone could not switch to the other system.",
		"state":   "The state partition does not mount, so neither system slot can be verified.",
	} {
		if s := mainScreen(reason, 3); len(s.body) == 0 || s.body[0] != want {
			t.Errorf("main %s: the body is %q, want it to start with %q", reason, s.body, want)
		}
	}
}

func TestWipeDefaultsToCancel(t *testing.T) {
	logTo(t)
	if got, _ := runScreen(t, wipeScreen(), 0, nil, keyEnter); got != "cancel" {
		t.Fatalf("OK at once chose %q, want cancel", got)
	}
	if got, _ := runScreen(t, wipeScreen(), 0, nil, keyDown, keyEnter); got != "wipe" {
		t.Fatalf("got %q, want wipe", got)
	}
	if got, _ := runScreen(t, wipeScreen(), 0, nil, keyDown, keyEsc); got != "back" {
		t.Fatalf("got %q, want back", got)
	}
}

func TestBundles(t *testing.T) {
	logTo(t)
	s := bundlesScreen("sda1", []string{"kario-0.7.raucb", "kario-0.8.raucb"})
	if got, _ := runScreen(t, s, 0, nil, keyDown, keyEnter); got != "kario-0.8.raucb" {
		t.Fatalf("got %q", got)
	}
	if got, _ := runScreen(t, s, 0, nil, keyDown, keyDown, keyDown, keyDown, keyEnter); got != "back" {
		t.Fatalf("got %q: the list ends at Back", got)
	}
}

func TestIdle(t *testing.T) {
	log := logTo(t)
	if got, _ := runScreen(t, mainScreen("boots", 3), 50*time.Millisecond, nil); got != "idle" {
		t.Fatalf("got %q, want idle", got)
	}
	if !strings.Contains(log(), "screen main: no key for 50ms") {
		t.Fatalf("log:\n%s", log())
	}
}

func TestView(t *testing.T) {
	log := logTo(t)
	f := filepath.Join(t.TempDir(), "logs.txt")
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	b.WriteString("\x1b[2Jescape\tend\n")
	if err := os.WriteFile(f, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	got, out := runScreen(t, viewScreen(f), 0, nil, keyDown, 109, 109, 109, 104, keyEsc)
	if got != "back" {
		t.Fatalf("got %q", got)
	}
	// 31 lines, 8 to a page (12 rows): down 1, three pages down stop at
	// the last page (23), a page up 15.
	l := log()
	for _, want := range []string{"line 1 of 31", "line 2 of 31", "line 10 of 31", "line 18 of 31", "line 24 of 31", "line 16 of 31"} {
		if !strings.Contains(l, "screen view, "+want) {
			t.Errorf("log lacks %q:\n%s", want, l)
		}
	}
	if strings.Contains(out.String(), "\x1b[2Jescape") || !strings.Contains(out.String(), "?[2Jescape    end") {
		t.Fatal("the text's escape reached the VT")
	}
}

func TestDraw(t *testing.T) {
	logTo(t)
	var out bytes.Buffer
	term := &term{out: &out, cols: 30, rows: 20}
	term.draw(mainScreen("boots", 3), 1, 0)
	got := out.String()
	for _, want := range []string{
		escClear,
		escReverse + " Kario rescue mode            " + escPlain,
		" The system did not come up 3\r\n times in a row.",
		"   Erase all data (factory\r\n   reset)\r\n",
		escReverse + " > Install an update from USB " + escPlain,
		escReverse + "   storage or an SD card      " + escPlain,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("screen lacks %q:\n%q", want, got)
		}
	}
	for _, l := range strings.Split(strings.ReplaceAll(got, escReverse, ""), "\r\n") {
		l = strings.ReplaceAll(strings.ReplaceAll(l, escPlain, ""), escSetup+escClear, "")
		if len([]rune(l)) > 30 {
			t.Errorf("a line wider than the screen: %q", l)
		}
	}
	if !strings.HasPrefix(got, escSetup+escClear) {
		t.Errorf("rescue mode's screen leaves the console's blanking: %q", got[:12])
	}
	// The data check's screen comes before a normal start: the panel is
	// not blanked under the system started.
	out.Reset()
	term.draw(busyScreen("checking", nil), 0, 0)
	if got := out.String(); !strings.HasPrefix(got, escCursorOff+escClear) || strings.Contains(got, "\x1b[9;") {
		t.Errorf("the checking screen sets the console's blanking: %q", got)
	}
}

func TestWrap(t *testing.T) {
	got := wrap("a bb ccc averyveryverylongword d", 8)
	want := []string{"a bb ccc", "averyver", "yverylon", "gword d"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("wrap = %q, want %q", got, want)
	}
}

func TestConsoleLang(t *testing.T) {
	for in, want := range map[string]string{"": "en", "zh-Hans": "zh-Hans", "zh-TW": "zh-Hant", "zh": "zh-Hans", "es": "es", "es-MX": "es", "en": "en", "fr": "en"} {
		if got := consoleLang(in); got != want {
			t.Errorf("consoleLang(%q) = %q, want %q", in, got, want)
		}
	}
	consoleSpanish := tr.In("es").T("Kario rescue mode")
	if consoleSpanish != "Modo de rescate de Kario" {
		t.Fatalf("es: %q", consoleSpanish)
	}
}

func TestScreenFor(t *testing.T) {
	for _, args := range [][]string{{"main"}, {"install"}, {"view"}, {"nosuch"}, {"bundles"}, {"message"}, {"busy"}} {
		if _, _, err := screenFor(args[0], args[1:]); err == nil {
			t.Errorf("screenFor %v took it", args)
		}
	}
	s, busy, err := screenFor("busy", []string{"installing", "kario-0.8.raucb"})
	if err != nil || !busy || s.title != "Installing kario-0.8.raucb..." || len(s.items) != 0 {
		t.Fatalf("busy: %+v %v %v", s, busy, err)
	}
	s, _, _ = screenFor("message", []string{"saved", "kario-rescue-20261130-0102", "sda1"})
	if s.body[0] != "In kario-rescue-20261130-0102 on sda1." {
		t.Fatalf("saved: %q", s.body)
	}
	// The rescue script's refusal to erase or install while the state
	// partition does not mount: the cause, and the device it names.
	s, _, _ = screenFor("message", []string{"no-state", "/dev/vda1"})
	if s.title != "The state partition does not mount" || len(s.body) != 2 || s.body[1] != "/dev/vda1" || len(s.items) != 1 {
		t.Fatalf("no-state: %+v", s)
	}
	// The rescue script's failed erase: tried again at the next start only
	// where its request is down, plainly not done where it is not.
	s, _, _ = screenFor("message", []string{"wipe-failed", "mount: I/O error"})
	if s.title != "Erasing did not finish" || len(s.body) != 2 || s.body[0] != "It is tried again at the next start." || s.body[1] != "mount: I/O error" {
		t.Fatalf("wipe-failed: %+v", s)
	}
	s, _, _ = screenFor("message", []string{"not-wiped", "mount: I/O error"})
	if s.title != "The data was not erased" || len(s.body) != 2 || s.body[0] != "It is not tried again at the next start." || s.body[1] != "mount: I/O error" {
		t.Fatalf("not-wiped: %+v", s)
	}
	// The rescue script's refusal to erase in place without the persistent
	// area a repair took: why, and the line that says where.
	s, _, _ = screenFor("message", []string{"no-persist", "no slots/ on /dev/vda5 after its repair"})
	if s.title != "The data was not erased" || len(s.body) != 2 || !strings.Contains(s.body[0], "theft protection") ||
		s.body[1] != "no slots/ on /dev/vda5 after its repair" || len(s.items) != 1 {
		t.Fatalf("no-persist: %+v", s)
	}
	// slot-abl's data_check, while the data partition is checked.
	s, busy, err = screenFor("busy", []string{"checking"})
	if err != nil || !busy || s.id != "busy checking" || s.title != "Checking the phone's storage..." || len(s.body) != 2 {
		t.Fatalf("checking: %+v %v %v", s, busy, err)
	}
}

// TestRestart: "restart bootloader" asks the kernel for a restart into the
// bootloader and says so in the kernel log, and where the kernel refuses,
// that too; nothing else restarts.
func TestRestart(t *testing.T) {
	lines := logTo(t)
	var got []string
	restart = func(cmd string) error {
		got = append(got, cmd)
		return fmt.Errorf("operation not permitted")
	}
	t.Cleanup(func() { restart = restartWith })
	for _, args := range [][]string{nil, {"recovery"}, {"bootloader", "now"}, {""}, {"Bootloader"}} {
		if st := restartMain(args); st != 2 {
			t.Fatalf("restart %q: status %d", args, st)
		}
	}
	if len(got) != 0 {
		t.Fatalf("restarted for a usage error: %q", got)
	}
	if st := restartMain([]string{"bootloader"}); st != 1 || len(got) != 1 || got[0] != "bootloader" {
		t.Fatalf("restart bootloader: status %d, the kernel asked %q", st, got)
	}
	if want := "phone-rescue: restarting into the bootloader\nphone-rescue: not restarted into the bootloader: operation not permitted\n"; lines() != want {
		t.Fatalf("kernel log %q, want %q", lines(), want)
	}
}

// TestOEMUnlockOff: the factory reset's "oemunlock off" clears the lowest
// bit of frp's last byte and nothing else; on is refused.
func TestOEMUnlockOff(t *testing.T) {
	d := t.TempDir()
	oemPaths = oemunlockcmd.Paths{Sys: filepath.Join(d, "sys"), Dev: filepath.Join(d, "dev")}
	t.Cleanup(func() { oemPaths = oemunlockcmd.System() })
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	part := func(dev, name string, last byte) {
		write(filepath.Join(oemPaths.Sys, dev, "uevent"), []byte("MAJOR=254\nDEVNAME="+dev+"\nDEVTYPE=partition\nPARTNAME="+name+"\n"))
		write(filepath.Join(oemPaths.Sys, dev, "ro"), []byte("0\n"))
		write(filepath.Join(oemPaths.Dev, dev), append(bytes.Repeat([]byte{0xa5}, 4095), last))
	}
	part("vda3", "misc", 0x81)
	part("vda4", "frp", 0x81)
	last := func(dev string) byte {
		raw, _ := os.ReadFile(filepath.Join(oemPaths.Dev, dev))
		return raw[len(raw)-1]
	}
	for _, args := range [][]string{nil, {"on"}, {"off", "on"}, {"status"}} {
		var out bytes.Buffer
		if got := oemunlockMain(args, &out); got != 2 || last("vda4") != 0x81 {
			t.Fatalf("oemunlock %q: status %d, frp's last byte %#x", args, got, last("vda4"))
		}
	}
	for range 2 {
		var out bytes.Buffer
		if got := oemunlockMain([]string{"off"}, &out); got != 0 || out.String() != "phone-oemunlock: not allowed\n" {
			t.Fatalf("oemunlock off: %d %q", got, out.String())
		}
		if last("vda4") != 0x80 || last("vda3") != 0x81 {
			t.Fatalf("frp's last byte %#x, misc's %#x", last("vda4"), last("vda3"))
		}
	}
	if err := os.Remove(filepath.Join(oemPaths.Sys, "vda4", "uevent")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if got := oemunlockMain([]string{"off"}, &out); got != oemunlockcmd.NoFrp {
		t.Fatalf("no frp: %d %q", got, out.String())
	}
}
