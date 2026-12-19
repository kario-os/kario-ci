package ime

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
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
