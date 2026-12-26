package ime

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
)

// pick commits word and waits for the user dictionary to have it.
func pick(e *Engine, word string) string {
	for i, c := range e.cands {
		if c.Text == word {
			text := e.commit(i)
			e.FlushUserDict(time.Minute)
			return text
		}
	}
	return ""
}

// userDictIn gives e a user dictionary in a directory of t's and returns
// its path. The dictionary is written behind the picks: t's cleanup waits
// for the writer, which would otherwise still write as t.TempDir's cleanup
// (registered before, so run after) empties the directory.
func userDictIn(t testing.TB, e *Engine) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "user.json")
	e.SetUserDict(path)
	u := e.user
	t.Cleanup(func() {
		if !u.flush(time.Minute) {
			t.Errorf("%s still being written a minute after the test", path)
		}
	})
	return path
}

func userWords(t *testing.T, path string) []string {
	t.Helper()
	var d userDict
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []string
	for _, w := range d.Words {
		out = append(out, w.Word)
	}
	return out
}

// A pick answers while the disk holds the user dictionary's write up (one
// fsync takes seconds beside a big write, and the Shell gives up on
// phone-imed after 2 s). The picks made meanwhile go into the writer's
// next write, and the copy is not written again within syncEvery.
func TestAPickDoesNotWaitForTheDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user.json")
	held, release := make(chan struct{}), make(chan struct{})
	var holding, releasing sync.Once
	statefile.WatchSyncs(func(p string) {
		if p == path {
			holding.Do(func() { close(held) })
			<-release
		}
	})
	let := func() { releasing.Do(func() { close(release) }) }
	e := New(QWERTY)
	e.SetUserDict(path)
	t.Cleanup(func() { let(); e.FlushUserDict(time.Minute); statefile.WatchSyncs(nil) })
	var picked []string
	for n, in := range []string{"shi", "ma", "ni", "hao"} {
		typeAll(e, in)
		if len(e.cands) < 2 {
			t.Fatalf("no candidates for %s", in)
		}
		word := e.cands[1].Text
		done := make(chan string, 1)
		go func() { done <- e.commit(1) }()
		select {
		case text := <-done:
			if text != word {
				t.Fatalf("picked %q, want %q", text, word)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("pick %d (%s) still waits for the dictionary's write after 10 s", n+1, word)
		}
		if n == 0 {
			select {
			case <-held:
			case <-time.After(time.Minute):
				t.Fatal("the dictionary was not written after the first pick")
			}
		}
		picked = append(picked, word)
		e.Cancel()
	}
	if e.FlushUserDict(0) {
		t.Fatal("the writer is done while the disk holds its write")
	}
	let()
	if !e.FlushUserDict(time.Minute) {
		t.Fatal("still writing a minute after the disk let the write go")
	}
	if got := userWords(t, path); len(got) != len(picked) {
		t.Errorf("the dictionary has %v, want the %d picks %v", got, len(picked), picked)
	}
	if got := userWords(t, path+statefile.Bak); len(got) != 1 || got[0] != picked[0] {
		t.Errorf("its copy has %v, want only the first pick %s (synced once a minute)", got, picked[0])
	}
}

// A write that fails (a full or read-only disk) leaves what was picked for
// the write after the next pick.
func TestAFailedWriteIsTriedAtTheNextPick(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "user.json")
	e := New(QWERTY)
	e.SetUserDict(path)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	typeAll(e, "shi")
	first := e.cands[3].Text
	pick(e, first)
	e.Cancel()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("written into a read-only directory: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	typeAll(e, "ma")
	second := e.cands[2].Text
	pick(e, second)
	e.Cancel()
	if got := userWords(t, path); len(got) != 2 || got[0] != first || got[1] != second {
		t.Errorf("after the failed write and the next pick: %v, want [%s %s]", got, first, second)
	}
}

func TestUserDictRanksPicks(t *testing.T) {
	e := New(QWERTY)
	path := userDictIn(t, e)
	typeAll(e, "shi")
	if len(e.cands) < 6 {
		t.Fatal("no candidates for shi")
	}
	rare := e.cands[5].Text
	for i := 0; i < 3; i++ {
		e.Cancel()
		typeAll(e, "shi")
		if pick(e, rare) == "" {
			t.Fatalf("%s not offered", rare)
		}
		e.Cancel()
	}
	again := New(QWERTY)
	again.SetUserDict(path)
	typeAll(again, "shi")
	if again.cands[0].Text != rare {
		t.Fatalf("after three picks %s is not first: %v", rare, texts(again)[:6])
	}
}

// The user dictionary cut short (the power going while it was written) is
// read from its copy, the picks up to its last synced write kept; with
// neither whole the engine starts with an empty one.
func TestUserDictFromItsCopy(t *testing.T) {
	e := New(QWERTY)
	path := userDictIn(t, e)
	typeAll(e, "shi")
	rare := e.cands[5].Text
	pick(e, rare)
	e.Cancel()
	typeAll(e, "shi")
	pick(e, e.cands[4].Text)
	e.Cancel()
	words := func(p string) int {
		var d userDict
		raw, _ := os.ReadFile(p)
		_ = json.Unmarshal(raw, &d)
		return len(d.Words)
	}
	if words(path) != 2 || words(path+".bak") != 1 {
		t.Fatalf("the second pick within a minute: %d words, %d in the copy", words(path), words(path+".bak"))
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, st.Size()/2); err != nil {
		t.Fatal(err)
	}
	again := New(QWERTY)
	again.SetUserDict(path)
	typeAll(again, "shi")
	if again.cands[0].Text != rare {
		t.Fatalf("the pick lost with the file cut short: %v", texts(again)[:6])
	}
	for _, p := range []string{path, path + ".bak"} {
		if err := os.WriteFile(p, []byte(`{"words":[{"w":`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fresh := New(QWERTY)
	fresh.SetUserDict(path)
	typeAll(fresh, "shi")
	if fresh.cands[0].Text == rare || len(fresh.user.Words) != 0 {
		t.Fatalf("neither whole: %v, %d words", texts(fresh)[:6], len(fresh.user.Words))
	}
}

// A user dictionary in a directory whose key is not in the kernel reads as
// locked (statefile.ErrLocked): the engine learns picks in memory only and
// writes nothing over it. Before, it read as none, and the first pick was
// written over it.
func TestUserDictInALockedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shell")
	path := filepath.Join(dir, "ime-user.json")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Locked})
	e := New(QWERTY)
	e.SetUserDict(path)
	typeAll(e, "shi")
	rare := e.cands[5].Text
	pick(e, rare)
	e.Cancel()
	for _, p := range []string{path, path + statefile.Bak, path + ".tmp"} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s written: %v", p, err)
		}
	}
	typeAll(e, "shi")
	if e.cands[0].Text != rare {
		t.Fatalf("the pick not learnt in memory: %v", texts(e)[:6])
	}
}

// phone-imed opens the user dictionary in the credential class's ime/,
// locked before the first unlock: it learns in memory and writes nothing.
// The first use after the directory opens reads the file and adds what was
// learnt meanwhile, each word's picks and latest use and the English
// followers, written once. Before, the dictionary stayed in memory without
// the file's words, and nothing was written until phone-imed started again.
func TestUserDictReadOnceItsDirectoryOpens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ime")
	path := filepath.Join(dir, "user.json")
	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Locked})
	e := New(QWERTY)
	e.SetUserDict(path)
	t.Cleanup(func() { e.FlushUserDict(time.Minute) })
	typeAll(e, "shi")
	if len(e.cands) < 8 {
		t.Fatal("no candidates for shi")
	}
	both, locked, kept := e.cands[5].Text, e.cands[6].Text, e.cands[7].Text
	for _, w := range []string{both, both, locked} {
		e.Cancel()
		typeAll(e, "shi")
		if pick(e, w) == "" {
			t.Fatalf("%s not offered", w)
		}
	}
	e.Cancel()
	e.SetMode(En)
	for _, w := range []string{"good", "evening"} {
		typeAll(e, w)
		pick(e, w)
		e.Cancel()
	}
	e.SetMode(Zh)
	for _, p := range []string{path, path + statefile.Bak, path + ".tmp"} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s written while locked: %v", p, err)
		}
	}
	typeAll(e, "shi")
	if e.cands[0].Text != both || e.cands[1].Text != locked {
		t.Fatalf("the picks not learnt in memory: %v", texts(e)[:8])
	}
	e.Cancel()

	// What the directory holds, written before this boot.
	old := &userDict{Words: []userWord{{Word: kept, Pinyin: "shi", Count: 3, Last: 100}, {Word: both, Pinyin: "shi", Count: 1, Last: 200}},
		Next: map[string][]string{"good": {"morning"}}}
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := statefile.WriteKeep(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	statefile.WatchSyncs(func(p string) {
		if p == path {
			writes.Add(1)
		}
	})
	t.Cleanup(func() { statefile.WatchSyncs(nil) })
	// Each look comes more than lockedCheck after the last use, so the
	// dictionary asks about its directory again. The file in this fake
	// locked directory reads: only the directory's state keeps it unread.
	look := func() {
		time.Sleep(1100 * time.Millisecond)
		e.Cancel()
		typeAll(e, "shi")
	}
	look()
	if n := e.user.count(kept, "shi"); n != 0 || writes.Load() != 0 {
		t.Fatalf("read or written while still locked: %s picked %d times, %d writes", kept, n, writes.Load())
	}

	statefiletest.Encrypt(t, map[string]statefile.Crypt{dir: statefile.Open})
	look()
	if got := texts(e)[:3]; got[0] != both || got[1] != kept || got[2] != locked {
		t.Errorf("once open: %v, want %s (1+2), %s (3), %s (1) first", texts(e)[:8], both, kept, locked)
	}
	if !e.FlushUserDict(time.Minute) {
		t.Fatal("still writing a minute after the directory opened")
	}
	if n := writes.Load(); n != 1 {
		t.Errorf("written %d times once open, want once", n)
	}
	var d userDict
	if raw, err := os.ReadFile(path); err != nil || json.Unmarshal(raw, &d) != nil {
		t.Fatalf("%s: %v", path, err)
	}
	counts := map[string]int{}
	for _, w := range d.Words {
		counts[w.Word+" "+w.Pinyin] = w.Count
		if w.Word == both && w.Last <= 200 {
			t.Errorf("%s last used at %d, the file's, not its pick while locked", both, w.Last)
		}
	}
	for w, n := range map[string]int{both + " shi": 3, kept + " shi": 3, locked + " shi": 1, "good ": 1, "evening ": 1} {
		if counts[w] != n {
			t.Errorf("%q picked %d times in the file, want %d (all: %v)", w, counts[w], n, counts)
		}
	}
	if got := d.Next["good"]; !slices.Equal(got, []string{"evening", "morning"}) {
		t.Errorf("good followed by %v in the file, want evening (learnt while locked) then morning", got)
	}
}

// Every key looks up each candidate in the user dictionary: a locked one
// asks the kernel about its directory at the first use and then at most
// once in lockedCheck, and not at all once read.
func TestALockedUserDictAsksTheKernelAtMostOnceASecond(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ime")
	var asked, crypt atomic.Int32
	crypt.Store(int32(statefile.Locked))
	statefile.FakeCrypt(func(d string) statefile.Crypt {
		if d == dir {
			asked.Add(1)
		}
		return statefile.Crypt(crypt.Load())
	})
	t.Cleanup(func() { statefile.FakeCrypt(nil) })
	e := New(QWERTY)
	e.SetUserDict(filepath.Join(dir, "user.json"))
	t.Cleanup(func() { e.FlushUserDict(time.Minute) })
	asked.Store(0)
	since := func(d time.Duration) {
		e.user.mu.Lock()
		e.user.checked = time.Now().Add(-d)
		e.user.mu.Unlock()
	}
	typeAll(e, "shi")
	pick(e, e.cands[3].Text)
	e.Cancel()
	typeAll(e, "zhongguo")
	if n := asked.Load(); n != 1 {
		t.Fatalf("asked %d times within %s, want once", n, lockedCheck)
	}
	since(lockedCheck)
	e.Cancel()
	typeAll(e, "shi")
	if n := asked.Load(); n != 2 {
		t.Fatalf("asked %d times, want once more %s on", n, lockedCheck)
	}

	crypt.Store(int32(statefile.Open))
	since(lockedCheck)
	e.Cancel()
	typeAll(e, "shi")
	e.FlushUserDict(time.Minute)
	read := asked.Load()
	e.Cancel()
	typeAll(e, "zhongguo")
	pick(e, e.cands[0].Text)
	if e.user.locked || asked.Load() != read {
		t.Errorf("locked %v, asked %d times after it was read", e.user.locked, asked.Load()-read)
	}
}

func TestUserDictLearnsPhrases(t *testing.T) {
	e := New(QWERTY)
	userDictIn(t, e)
	typeAll(e, "wodemingzi")
	for _, part := range []string{zh("wode"), zh("mingzi")} {
		if pick(e, part) == "" {
			t.Fatalf("%s not offered: %v", part, texts(e))
		}
	}
	e.Cancel()
	typeAll(e, "wodemingzi")
	if e.cands[0].Text != zh("wodemingzi") {
		t.Fatalf("the phrase picked in pieces is not learnt: %v", texts(e)[:4])
	}
	t9 := New(T9Pad)
	t9.user = e.user
	typeAll(t9, "9633646494")
	if t9.cands[0].Text != zh("wodemingzi") {
		t.Fatalf("9-key does not find the learnt phrase: %v", texts(t9)[:4])
	}
}

func TestEnglishNextWord(t *testing.T) {
	e := New(QWERTY)
	userDictIn(t, e)
	e.SetMode(En)
	for _, w := range []string{"good", "morning"} {
		typeAll(e, w)
		pick(e, w)
		e.Cancel()
	}
	typeAll(e, "good")
	pick(e, "good")
	if !e.assoc || len(e.cands) == 0 || e.cands[0].Text != " morning" {
		t.Fatalf("after good: %v", texts(e))
	}
}

// The emoji picked from the symbol table are kept in the user dictionary
// newest first, each once, up to maxEmoji: the engine started again on it
// has them. Nothing else is taken for one.
func TestUserDictKeepsTheRecentEmoji(t *testing.T) {
	if New(QWERTY).RecentEmoji() != nil {
		t.Fatal("recent emoji without a user dictionary")
	}
	e := New(QWERTY)
	path := userDictIn(t, e)
	for _, s := range []string{"\U0001F602", "\u2764\uFE0F", "\U0001F44D", "\U0001F602", "", strings.Repeat("\U0001F602", maxEmojiBytes/4+1), "\xff"} {
		e.UsedEmoji(s)
	}
	want := []string{"\U0001F602", "\U0001F44D", "\u2764\uFE0F"}
	if got := e.RecentEmoji(); !slices.Equal(got, want) {
		t.Fatalf("recent %q, want %q", got, want)
	}
	if !e.FlushUserDict(time.Minute) {
		t.Fatal("still writing after a minute")
	}
	again := New(QWERTY)
	again.SetUserDict(path)
	t.Cleanup(func() { again.FlushUserDict(time.Minute) })
	if got := again.RecentEmoji(); !slices.Equal(got, want) {
		t.Fatalf("read again: %q, want %q", got, want)
	}
	for i := range maxEmoji + 5 {
		again.UsedEmoji(string(rune(0x1F600 + i)))
	}
	if got := again.RecentEmoji(); len(got) != maxEmoji || got[0] != string(rune(0x1F600+maxEmoji+4)) || slices.Contains(got, want[0]) {
		t.Errorf("after %d more: %q", maxEmoji+5, got)
	}
}

// A dictionary read once its directory opens keeps the emoji used while it
// was locked first, then the file's.
func TestUserDictMergesTheRecentEmoji(t *testing.T) {
	u := &userDict{Emoji: []string{"\U0001F602", "\U0001F44D"}, Next: map[string][]string{}}
	u.merge(&userDict{Emoji: []string{"\U0001F44D", "\U0001F525"}, Next: map[string][]string{}})
	if want := []string{"\U0001F602", "\U0001F44D", "\U0001F525"}; !slices.Equal(u.Emoji, want) {
		t.Errorf("merged %q, want %q", u.Emoji, want)
	}
}

func TestFuzzyPinyin(t *testing.T) {
	e := New(QWERTY)
	typeAll(e, "zongguo")
	if has(texts(e), zh("zhongguo"), 5) {
		t.Fatal("zhongguo's word for zongguo without fuzzy pinyin")
	}
	e.Cancel()
	e.Fuzzy = true
	typeAll(e, "zongguo")
	if !has(texts(e), zh("zhongguo"), 5) {
		t.Fatalf("fuzzy z=zh: %v", texts(e)[:5])
	}
	e.Cancel()
	typeAll(e, "henglan")
	if !has(texts(e), zh("hennan"), 8) {
		t.Fatalf("fuzzy eng=en: %v", texts(e)[:8])
	}
	d := load()
	if v := d.variants("zhang"); len(v) < 3 {
		t.Fatalf("variants of zhang: %v", v)
	}
}
