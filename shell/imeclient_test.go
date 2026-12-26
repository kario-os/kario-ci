package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/programs/imed"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
)

func runeKeys(s string) []ime.Key {
	var out []ime.Key
	for _, r := range s {
		out = append(out, ime.Key{Name: "rune", Rune: r})
	}
	return out
}

// committed is what an engine of its own, without a user dictionary,
// commits for keys in mode, and what it composes after them.
func committed(pad ime.Keypad, mode ime.Mode, keys ...ime.Key) (string, string) {
	e := ime.New(pad)
	e.SetMode(mode)
	text := ""
	for _, k := range keys {
		_, t := e.Handle(k)
		text += t
	}
	if !e.Composing() {
		return text, ""
	}
	return text, e.Preedit()
}

// imedOf serves phone-imed's handler for e on a socket of its own, which a
// call for which hang says so holds up until the test ends; the calls it
// held up have returned (a pick's write behind them begun) before the
// cleanups registered earlier run.
func imedOf(t *testing.T, e *ime.Engine, hang func(method string, k ime.Key) bool) (string, *fakeProc) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), svc.ImedSock)
	h := imed.Handler(e)
	release := make(chan struct{})
	var mu sync.Mutex
	var held []chan struct{}
	p := startFakeProc(t, sock, func(method string, params json.RawMessage) (any, error) {
		var k ime.Key
		_ = json.Unmarshal(params, &k)
		if hang != nil && hang(method, k) {
			done := make(chan struct{})
			defer close(done)
			mu.Lock()
			held = append(held, done)
			mu.Unlock()
			<-release
		}
		return h(method, params)
	})
	t.Cleanup(func() {
		p.crash()
		close(release)
		mu.Lock()
		defer mu.Unlock()
		for _, done := range held {
			<-done
		}
	})
	return sock, p
}

func typeInto(t *testing.T, c *imeClient, keys []ime.Key) {
	t.Helper()
	for _, k := range keys {
		if ok, text := c.Handle(k); !ok || text != "" {
			t.Fatalf("%+v: handled=%v text=%q, want it composing", k, ok, text)
		}
	}
	if !c.Remote() || !c.Composing() {
		t.Fatalf("remote=%v composing=%v, want the word composing in phone-imed", c.Remote(), c.Composing())
	}
}

// A pick in phone-imed on a disk slower than imeTimeout for the user
// dictionary's synced write (file, copy, directory; the first pick of each
// imed makes one): here the dictionary's syncs wait until the test ends.
// The pick answers all the same, with the candidate, and keys still go to
// imed. A pick that waits for the disk has the Shell give up on imed, and
// the word composed there goes: qichuang and a space put nothing in.
func TestImedPickOnASlowDisk(t *testing.T) {
	dict := filepath.Join(t.TempDir(), "user.json")
	release := make(chan struct{})
	var held sync.Once
	heldUp := make(chan struct{})
	statefile.WatchSyncs(func(p string) {
		if p == dict {
			held.Do(func() { close(heldUp) })
			<-release
		}
	})
	e := ime.New(ime.QWERTY)
	e.SetUserDict(dict)
	t.Cleanup(func() {
		e.FlushUserDict(time.Minute)
		statefile.WatchSyncs(nil)
	})
	word := runeKeys("qichuang")
	want, _ := committed(ime.QWERTY, ime.Zh, append(word, ime.Key{Name: "rune", Rune: ' '})...)
	sock, _ := imedOf(t, e, nil)
	t.Cleanup(func() { close(release) })
	c := newIMEClient(sock, "", ime.QWERTY, t.Logf)
	typeInto(t, c, word)
	began := time.Now()
	ok, text := c.Handle(ime.Key{Name: "rune", Rune: ' '})
	if !ok || text != want {
		t.Fatalf("qichuang and a space committed %q (handled=%v) after %s, want %q", text, ok, time.Since(began).Round(time.Millisecond), want)
	}
	select {
	case <-heldUp:
	case <-time.After(time.Minute):
		t.Fatal("the pick did not write the user dictionary")
	}
	if !c.Remote() {
		t.Error("keys no longer go to phone-imed: the Shell gave up on it while the disk held the dictionary's write")
	}
}

// When phone-imed does not answer (it hangs: the CPU, the disk under its
// mapped dictionary) or dies half-way through a word, the built-in engine
// takes the word on: the key goes on as it would have in imed. Where imed's
// user dictionary ranked the candidates otherwise, a key that would commit
// one the user did not see is kept from the word, which stays for the user
// to pick from what shows now.
func TestImedLostMidWordKeepsTheWord(t *testing.T) {
	space, enter, backspace := ime.Key{Name: "rune", Rune: ' '}, ime.Key{Name: "enter"}, ime.Key{Name: "backspace"}
	keyed := func(want ime.Key) func(string, ime.Key) bool {
		return func(method string, k ime.Key) bool { return method == svc.IMEKey && k == want }
	}
	for _, tc := range []struct {
		name string
		pad  ime.Keypad
		word string
		key  ime.Key
		died bool
	}{
		{name: "hung at the space", pad: ime.QWERTY, word: "qichuang", key: space},
		{name: "hung at a digit", pad: ime.QWERTY, word: "qichuang", key: ime.Key{Name: "rune", Rune: '2'}},
		{name: "hung at backspace", pad: ime.QWERTY, word: "qichuang", key: backspace},
		{name: "died before enter", pad: ime.QWERTY, word: "shanghai", key: enter, died: true},
		{name: "died before backspace", pad: ime.QWERTY, word: "shanghai", key: backspace, died: true},
		{name: "9-key hung at OK", pad: ime.T9Pad, word: "746854", key: enter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keys := runeKeys(tc.word)
			want, preedit := committed(tc.pad, ime.Zh, append(keys, tc.key)...)
			if want == "" && preedit == "" {
				t.Fatalf("%s then %s: an engine of its own neither commits nor composes", tc.word, tc.key.Name)
			}
			var hang func(string, ime.Key) bool
			if !tc.died {
				hang = keyed(tc.key)
			}
			sock, p := imedOf(t, ime.New(tc.pad), hang)
			c := newIMEClient(sock, "", tc.pad, t.Logf)
			typeInto(t, c, keys)
			if tc.died {
				p.crash()
			}
			ok, text := c.Handle(tc.key)
			if !ok || text != want {
				t.Fatalf("%s after %s: handled=%v text=%q, want %q", tc.key.Name, tc.word, ok, text, want)
			}
			if c.Remote() {
				t.Error("keys still go to phone-imed")
			}
			if c.Composing() != (preedit != "") || preedit != "" && c.Preedit() != preedit {
				t.Errorf("composing=%v preedit=%q, want %q", c.Composing(), c.Preedit(), preedit)
			}
		})
	}
	t.Run("ranked by the user dictionary", func(t *testing.T) {
		t.Parallel()
		e := ime.New(ime.QWERTY)
		e.SetUserDict(filepath.Join(t.TempDir(), "user.json"))
		t.Cleanup(func() { e.FlushUserDict(time.Minute) })
		shi := runeKeys("shi")
		for range 3 {
			for _, k := range append(shi, ime.Key{Name: "rune", Rune: '2'}) {
				e.Handle(k)
			}
			e.Cancel()
		}
		sock, _ := imedOf(t, e, keyed(space))
		c := newIMEClient(sock, "", ime.QWERTY, t.Logf)
		typeInto(t, c, shi)
		seen := c.Rows()
		if ok, text := c.Handle(space); !ok || text != "" {
			t.Fatalf("the space imed did not answer: handled=%v text=%q, want it kept from the word whose candidates changed", ok, text)
		}
		if !c.Composing() || c.Preedit() != "shi" || c.Remote() {
			t.Fatalf("composing=%v preedit=%q remote=%v, want shi composing in the built-in engine", c.Composing(), c.Preedit(), c.Remote())
		}
		if rows := c.Rows(); len(rows) == 0 || len(seen) == 0 || rows[0].Items[0] == seen[0].Items[0] {
			t.Fatalf("the candidates are %v, imed's were %v: want the built-in engine's, without the user's ranking", rows, seen)
		}
		want, _ := committed(ime.QWERTY, ime.Zh, append(shi, space)...)
		if ok, text := c.Handle(space); !ok || text != want {
			t.Errorf("the next space: handled=%v text=%q, want %q", ok, text, want)
		}
	})
	t.Run("a letter tapped as imed hangs", func(t *testing.T) {
		t.Parallel()
		sock, _ := imedOf(t, ime.New(ime.T9Pad), func(method string, _ ime.Key) bool { return method == svc.IMETick })
		c := newIMEClient(sock, "", ime.T9Pad, t.Logf)
		c.SetMode(ime.Abc)
		for _, k := range runeKeys("22") {
			if ok, text := c.Handle(k); !ok || text != "" {
				t.Fatalf("%c: handled=%v text=%q", k.Rune, ok, text)
			}
		}
		if text := c.Tick(); text != "" || !c.Composing() || c.Remote() {
			t.Fatalf("the tick imed did not answer: %q, composing=%v remote=%v, want the letter pending in the built-in engine", text, c.Composing(), c.Remote())
		}
		e := ime.New(ime.T9Pad)
		e.SetMode(ime.Abc)
		for _, k := range runeKeys("22") {
			e.Handle(k)
		}
		time.Sleep(ime.MultiTapTimeout)
		want := e.Tick()
		if text := c.Tick(); text != want || want == "" {
			t.Errorf("after the timeout the tick put in %q, want %q", text, want)
		}
	})
}

// The emoji picked from the symbol table are kept in phone-imed's user
// dictionary, which gives them, newest first, to a Shell started again
// too; while imed does not answer there are none (the built-in engine
// keeps no dictionary of its own beside imed's).
func TestImedKeepsTheRecentEmoji(t *testing.T) {
	e := ime.New(ime.QWERTY)
	e.SetUserDict(filepath.Join(t.TempDir(), "user.json"))
	t.Cleanup(func() { e.FlushUserDict(time.Minute) })
	sock, p := imedOf(t, e, nil)
	c := newIMEClient(sock, "", ime.QWERTY, t.Logf)
	tears, heart := "\U0001F602", "\U0001F60D"
	if got := c.Emoji(""); len(got) != 0 {
		t.Fatalf("recent emoji before any: %q", got)
	}
	c.Emoji(tears)
	if got, want := c.Emoji(heart), []string{heart, tears}; !slices.Equal(got, want) {
		t.Fatalf("recent %q, want %q", got, want)
	}
	if got, want := newIMEClient(sock, "", ime.QWERTY, t.Logf).Emoji(""), []string{heart, tears}; !slices.Equal(got, want) || !slices.Equal(e.RecentEmoji(), want) {
		t.Fatalf("the Shell started again gets %q, imed keeps %q, want %q", got, e.RecentEmoji(), want)
	}
	p.crash()
	if got := c.Emoji(tears); got != nil {
		t.Errorf("imed gone: %q", got)
	}
}

// Without an imed socket the Shell's built-in engine keeps the user
// dictionary in shell/, but not where phone-datakeys started (a board whose
// data is encrypted): there the socket is missing only where phone-datakeys
// held it back, the dictionary's ime/ in the credential class not being as
// listed, and the words the user picks stay out of the Shell's device class.
func TestNoUserDictionaryInTheShellWhereImedIsHeldBack(t *testing.T) {
	for _, held := range []bool{false, true} {
		state, run, apps := t.TempDir(), t.TempDir(), t.TempDir()
		if held {
			if err := os.MkdirAll(datacrypt.HeldDir(run), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(datacrypt.HeldDir(run), "phone-imed.socket"), []byte("ime: not encrypted and not empty, listed as ce\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.MkdirAll(filepath.Join(apps, "sys"), 0o755)
		_ = os.WriteFile(filepath.Join(apps, "sys", "manifest.json"), []byte(`{"id": "com.test.sys", "name": "Sys", "exec": "true"}`), 0o644)
		c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: run, StateDir: state, Log: testLog(t)})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range append(runeKeys("shi"), ime.Key{Name: "rune", Rune: ' '}) {
			c.ime.Handle(k)
		}
		if !c.ime.flush(time.Minute) {
			t.Fatal("the user dictionary still being written after a minute")
		}
		_, err = os.Stat(filepath.Join(state, "shell", "ime-user.json"))
		if kept := err == nil; kept == held {
			t.Errorf("phone-imed held back %v: the Shell's user dictionary kept %v (%v)", held, kept, err)
		}
	}
}
