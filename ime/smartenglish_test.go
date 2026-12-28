package ime

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
)

// smartRig types into a Smart English engine as the Shell does: each key
// with the text before the cursor; out is the field.
type smartRig struct {
	e   *Engine
	out strings.Builder
}

func newSmartRig(t *testing.T, user bool) *smartRig {
	r := &smartRig{e: New(T9Pad)}
	clock := time.Unix(0, 0)
	r.e.now = func() time.Time { clock = clock.Add(100 * time.Millisecond); return clock }
	if user {
		userDictIn(t, r.e)
	}
	r.e.SetMode(En)
	return r
}

// A test that typed with a smart rig ends once the user dictionary has
// what was picked: a writer behind the picks still writing as t.TempDir's
// cleanup empties the directory fails the test ("directory not empty").
// Here the dictionary's first write is held up past the end of the test.
func TestSmartEnglishRigWaitsForTheUserDict(t *testing.T) {
	var held sync.Once
	statefile.WatchSyncs(func(string) { held.Do(func() { time.Sleep(200 * time.Millisecond) }) })
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	var e *Engine
	t.Run("typed", func(t *testing.T) {
		// The directory's removal, registered first, runs last.
		t.TempDir()
		t.Cleanup(func() {
			if !e.FlushUserDict(0) {
				t.Error("the user dictionary is still being written as the test's directory goes")
			}
		})
		r := newSmartRig(t, true)
		e = r.e
		r.word(t, "good")
	})
	e.FlushUserDict(time.Minute)
}

func (r *smartRig) press(keys ...Key) {
	for _, k := range keys {
		k.Before = r.out.String()
		handled, s := r.e.Handle(k)
		r.out.WriteString(s)
		if !handled && k.Name == "rune" {
			r.out.WriteRune(k.Rune)
		}
	}
}

// word types w's digits, * until it shows, and 0.
func (r *smartRig) word(t *testing.T, w string) {
	t.Helper()
	r.press(ksRunes(T9(w))...)
	for range 12 {
		if strings.EqualFold(r.e.Preedit(), w) {
			r.press(ksRune('0'))
			return
		}
		r.press(ksRune('*'))
	}
	t.Fatalf("%s is not offered: %v", w, texts(r.e))
}

// Smart English writes in sentence case, as Nokia's predictive text: a
// capital at the start of the text and after a full stop, none after a
// word, in an e-mail address or on a word with capitals of its own.
func TestSmartEnglishSentenceCase(t *testing.T) {
	e := New(T9Pad)
	e.SetMode(En)
	for _, c := range []struct {
		before  string
		address bool
		word    string
		want    string
	}{
		{"", false, "hello", "Hello "},
		{"Hi. ", false, "hello", "Hello "},
		{"\u4f60\u597d\u3002", false, "hello", "Hello "},
		{"Hi ", false, "hello", "hello "},
		{"", true, "hello", "hello "},
		{"", false, "iPhone", "iPhone "},
	} {
		e.Cancel()
		for _, r := range T9(c.word) {
			e.Handle(Key{Name: "rune", Rune: r, Before: c.before, Address: c.address})
		}
		shown, row := e.Preedit(), e.Rows()[0].Items[0]
		if _, got := e.Handle(Key{Name: "rune", Rune: '0', Before: c.before, Address: c.address}); got != c.want || shown+" " != got || row != shown {
			t.Errorf("%s after %q (address %v): typed %q, showing %q and %q", c.word, c.before, c.address, got, shown, row)
		}
	}
}

// 1 in Smart English lists the ASCII marks, as multi-tap's 1 and Nokia's
// predictive text: Chinese ones only after Chinese, for an English word
// in a Chinese sentence.
func TestSmartEnglishPunctuation(t *testing.T) {
	for _, c := range []struct{ before, want string }{
		{"", "."},
		{"I'm on my way", "."},
		{"OK, ", "."},
		{"\u6211\u7528 ", "\uff0c"},
		{"\u6211\u7528 Kario 2 ", "\uff0c"},
	} {
		for _, digits := range []string{"", "4663"} {
			e := New(T9Pad)
			e.SetMode(En)
			for _, r := range digits + "1" {
				e.Handle(Key{Name: "rune", Rune: r, Before: c.before})
			}
			if _, got := e.Handle(Key{Name: "enter", Before: c.before}); got != c.want {
				t.Errorf("1 after %q%s: %q, want %q", c.before, digits, got, c.want)
			}
		}
	}
}

// A next word picked after the space that 0 typed goes in with a space
// after it, not a second one before it, and the suggestions go on from it
// (it is learnt as a typed word).
func TestEnglishNextWordAfterASpace(t *testing.T) {
	r := newSmartRig(t, true)
	for _, w := range []string{"good", "morning", "to", "you"} {
		r.word(t, w)
	}
	r.e.Cancel()
	r.out.Reset()
	r.word(t, "good")
	r.press(ksNamed("enter"), ksNamed("enter"))
	if got := r.out.String(); got != "Good morning to " {
		t.Fatalf("good, then the suggestion twice: %q", got)
	}
}

// A word Smart English does not know: # goes to Abc without typing its
// digits, the word is spelt there, and Smart English offers it from then
// on, in place of the digits (Nokia's Spell).
func TestSmartEnglishLearnsSpeltWords(t *testing.T) {
	r := newSmartRig(t, true)
	r.press(ksRunes(T9("taobao"))...)
	if got := texts(r.e); len(got) != 1 || got[0] != T9("taobao") {
		t.Fatalf("Smart English knows taobao: %v", got)
	}
	r.press(ksRune('#'))
	if r.out.String() != "" || r.e.Mode != Abc {
		t.Fatalf("# on digits without a word typed %q, mode %s", r.out.String(), r.e.Mode)
	}
	r.press(multiTapKeys("taobao")...)
	r.press(ksRune('0'))
	r.press(ksRepeat(ksRune('#'), 5)...)
	if r.e.Mode != En || r.out.String() != "Taobao " {
		t.Fatalf("spelt %q, back in %s", r.out.String(), r.e.Mode)
	}
	r.press(ksRunes(T9("taobao"))...)
	if texts(r.e)[0] != "taobao" {
		t.Fatalf("the spelt word is not offered: %v", texts(r.e))
	}
	r.press(ksRune('0'))
	if got := r.out.String(); got != "Taobao taobao " {
		t.Fatalf("typed %q", got)
	}
}

// The parts of an e-mail or web address spelt in abc are not words: they
// do not go into the user dictionary.
func TestAddressPartsAreNotLearnt(t *testing.T) {
	r := newSmartRig(t, true)
	r.e.SetMode(Lower)
	for _, k := range append(multiTapKeys("taobao"), ksRune('1'), ksRune('0')) {
		k.Address = true
		r.press(k)
	}
	if !strings.HasPrefix(r.out.String(), "taobao") {
		t.Fatalf("spelt %q", r.out.String())
	}
	r.e.SetMode(En)
	r.press(ksRunes(T9("taobao"))...)
	if got := texts(r.e); len(got) != 1 || got[0] != T9("taobao") {
		t.Fatalf("Smart English learnt an address part: %v", got)
	}
}
