package ime

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/statefile"
)

// The user dictionary (adaptive ranking and learnt words): words the user
// picks rise in the candidates, phrases picked in pieces (zhongguo then
// yinhang for zhongguoyinhang) are learnt as one, English words learn
// what usually follows them (next-word prediction from the user's own
// typing), and the emoji picked from the symbol table come first there
// next time. It lives in a file the shell keeps in its state; nothing
// leaves the device.

const (
	maxUserWords = 5000
	maxNext      = 2000
	maxFollowers = 5
	// maxEmoji: the recent emoji kept, the symbol table's first page of
	// them (shell/symbols.go); maxEmojiBytes: the longest one taken (a
	// family of four joined with ZWJ is 25 bytes).
	maxEmoji      = 24
	maxEmojiBytes = 64
	syncEvery     = time.Minute
	// lockedCheck: how often a use asks the kernel whether a dictionary
	// locked when opened has its directory open now.
	lockedCheck = time.Second
)

type userWord struct {
	Word   string `json:"w"`
	Pinyin string `json:"p,omitempty"` // syllables separated by spaces; "" for English
	Count  int    `json:"n"`
	Last   int64  `json:"t"`
	// spelt is what a keyboard types for it (the pinyin's letters, or the
	// English word), digits what the 9-key pad does.
	spelt, digits string
}

func newUserWord(word, pinyin string, count int, last int64) userWord {
	w := userWord{Word: word, Pinyin: pinyin, Count: count, Last: last}
	w.spell()
	return w
}

func (w *userWord) spell() {
	w.spelt = strings.ReplaceAll(w.Pinyin, " ", "")
	if w.Pinyin == "" {
		w.spelt = w.Word
	}
	w.digits = T9(w.spelt)
}

type userDict struct {
	mu    sync.Mutex
	path  string
	Words []userWord          `json:"words"`
	Next  map[string][]string `json:"next"`            // English word -> recent followers, newest first
	Emoji []string            `json:"emoji,omitempty"` // picked from the symbol table, newest first
	// at finds a word in Words by userKey: every key typed looks up each
	// candidate, and the dictionary holds up to maxUserWords.
	at    map[string]int
	dirty bool
	// locked: the file was locked (statefile.ErrLocked) when read, in a
	// directory of the credential class before the first unlock, and may
	// well hold the user's words: what is learnt stays in memory and
	// nothing is written until a use finds the directory open (reopen).
	locked bool
	// checked: when reopen last asked the kernel.
	checked time.Time
	// synced: when the dictionary's last write with statefile.WriteKeep
	// began.
	synced time.Time
	// writing is closed when the writer is done; nil while none runs.
	writing chan struct{}
}

// openUser reads the user dictionary at path. A locked one starts empty,
// learning in memory only, and is read at the first use after its
// directory opens (reopen).
func openUser(path string) *userDict {
	u := &userDict{path: path}
	if !u.read() {
		log.Printf("ime: %s: locked; learning in memory until its directory opens", path)
		u.locked = true
	}
	u.index()
	return u
}

// read decodes the file into u, from its copy where it is damaged, empty
// where neither is whole; false: its directory is locked, nothing read.
func (u *userDict) read() bool {
	bak, err := statefile.ReadJSON(u.path, u)
	if u.Next == nil {
		u.Next = map[string][]string{}
	}
	switch {
	case bak:
		log.Printf("ime: %s: damaged, read from its copy", u.path)
	case errors.Is(err, statefile.ErrDamaged):
		log.Printf("ime: %s: %v; starting with an empty user dictionary", u.path, err)
	case errors.Is(err, statefile.ErrLocked):
		return false
	}
	return true
}

// reopen reads a dictionary that was locked once its directory is open,
// asking the kernel at most once in lockedCheck: the file's words with
// what was learnt meanwhile added, then written. Until then nothing is
// written over the file. u.mu is held.
func (u *userDict) reopen() {
	if !u.locked {
		return
	}
	now := time.Now()
	if now.Sub(u.checked) < lockedCheck {
		return
	}
	u.checked = now
	if statefile.DirCrypt(filepath.Dir(u.path)) == statefile.Locked {
		return
	}
	file := &userDict{path: u.path}
	if !file.read() {
		return
	}
	learnt := len(u.Words)
	u.merge(file)
	u.locked = false
	log.Printf("ime: %s: read now its directory is open, %d words learnt meanwhile added", u.path, learnt)
	u.save()
}

// merge puts into u the file's words, followers and emoji with what u
// learnt while the file was locked: each word's picks added up and its
// latest use kept, the followers and emoji used since first, within
// maxUserWords, maxNext and maxEmoji.
func (u *userDict) merge(file *userDict) {
	at := make(map[string]int, len(file.Words))
	for i, w := range file.Words {
		at[userKey(w.Word, w.Pinyin)] = i
	}
	words := file.Words
	for _, w := range u.Words {
		if i, ok := at[userKey(w.Word, w.Pinyin)]; ok {
			words[i].Count += w.Count
			words[i].Last = max(words[i].Last, w.Last)
			continue
		}
		at[userKey(w.Word, w.Pinyin)] = len(words)
		words = append(words, w)
	}
	next := file.Next
	for prev, list := range u.Next {
		list = slices.Clone(list)
		for _, w := range next[prev] {
			if !slices.Contains(list, w) && len(list) < maxFollowers {
				list = append(list, w)
			}
		}
		next[prev] = list
	}
	for k := range next {
		if len(next) <= maxNext {
			break
		}
		if _, learnt := u.Next[k]; !learnt {
			delete(next, k)
		}
	}
	u.Words, u.Next, u.Emoji = words, next, recent(u.Emoji, file.Emoji...)
	u.index()
	u.forget()
}

// recent is the emoji first, then the rest not among them, within
// maxEmoji.
func recent(first []string, rest ...string) []string {
	var out []string
	for _, e := range append(slices.Clone(first), rest...) {
		if !slices.Contains(out, e) && len(out) < maxEmoji {
			out = append(out, e)
		}
	}
	return out
}

func userKey(word, pinyin string) string { return word + "\x00" + pinyin }

// index rebuilds at and the words' spellings; u.mu is held or u is new.
func (u *userDict) index() {
	u.at = make(map[string]int, len(u.Words))
	for i := range u.Words {
		u.Words[i].spell()
		u.at[userKey(u.Words[i].Word, u.Words[i].Pinyin)] = i
	}
}

// save has the dictionary written after a pick, by one writer behind it:
// the pick never waits for the disk, where one fsync takes seconds beside
// a big write (an update installing to the other slot, an app, a camera
// burst) and the Shell gives up on phone-imed after 2 s. The picks made
// while the writer writes go into its next write. It writes synced and with
// the copy (statefile.WriteKeep) at most once in syncEvery, renamed without
// fsync otherwise: a crash loses the picks not yet written (none on a quiet
// disk, where the writer starts at once and takes milliseconds; the last
// seconds' on a busy one), a power cut those since the last synced write
// began, at most syncEvery and the time the disk takes for a synced write.
// u.mu is held.
func (u *userDict) save() {
	if u.locked {
		return
	}
	if u.writing == nil {
		u.writing = make(chan struct{})
		go u.write()
	}
}

// write is the writer: it runs until what was picked is written, or a
// write fails (the next pick tries again).
func (u *userDict) write() {
	u.mu.Lock()
	defer u.mu.Unlock()
	for u.dirty {
		raw, _ := json.Marshal(u)
		now := time.Now()
		keep := now.Sub(u.synced) >= syncEvery
		u.dirty = false
		u.mu.Unlock()
		var err error
		if keep {
			err = statefile.WriteKeep(u.path, raw, 0o600)
		} else {
			tmp := u.path + ".tmp"
			if err = os.WriteFile(tmp, raw, 0o600); err == nil {
				err = os.Rename(tmp, u.path)
			}
		}
		u.mu.Lock()
		if err != nil {
			u.dirty = true
			break
		}
		if keep {
			u.synced = now
		}
	}
	close(u.writing)
	u.writing = nil
}

// flush waits up to d for the writer; false: it is still writing.
func (u *userDict) flush(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		u.mu.Lock()
		w := u.writing
		u.mu.Unlock()
		if w == nil {
			return true
		}
		select {
		case <-w:
		case <-t.C:
			return false
		}
	}
}

// picked records a committed candidate.
func (u *userDict) picked(word, pinyin string) {
	if word == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	now := time.Now().Unix()
	if i, ok := u.at[userKey(word, pinyin)]; ok {
		u.Words[i].Count++
		u.Words[i].Last = now
		u.dirty = true
		u.save()
		return
	}
	u.at[userKey(word, pinyin)] = len(u.Words)
	u.Words = append(u.Words, newUserWord(word, pinyin, 1, now))
	u.forget()
	u.dirty = true
	u.save()
}

// forget drops the least used words past maxUserWords, oldest first. u.mu
// is held.
func (u *userDict) forget() {
	if len(u.Words) <= maxUserWords {
		return
	}
	sort.Slice(u.Words, func(a, b int) bool {
		if u.Words[a].Count != u.Words[b].Count {
			return u.Words[a].Count > u.Words[b].Count
		}
		return u.Words[a].Last > u.Words[b].Last
	})
	u.Words = u.Words[:maxUserWords]
	u.index()
}

// followed records that next was typed right after prev (English).
func (u *userDict) followed(prev, next string) {
	prev, next = strings.ToLower(prev), strings.ToLower(next)
	if prev == "" || next == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	list := []string{next}
	for _, w := range u.Next[prev] {
		if w != next && len(list) < maxFollowers {
			list = append(list, w)
		}
	}
	u.Next[prev] = list
	if len(u.Next) > maxNext {
		for k := range u.Next {
			if k != prev {
				delete(u.Next, k)
				break
			}
		}
	}
	u.dirty = true
	u.save()
}

// usedEmoji records an emoji picked from the symbol table, first of the
// recent ones.
func (u *userDict) usedEmoji(e string) {
	if e == "" || len(e) > maxEmojiBytes || !utf8.ValidString(e) {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	u.Emoji = recent([]string{e}, u.Emoji...)
	u.dirty = true
	u.save()
}

// recentEmoji are the emoji picked from the symbol table, newest first.
func (u *userDict) recentEmoji() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	return slices.Clone(u.Emoji)
}

func (u *userDict) count(word, pinyin string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	if i, ok := u.at[userKey(word, pinyin)]; ok {
		return u.Words[i].Count
	}
	return 0
}

// phrases are learnt Chinese words whose whole reading the input spells:
// the letters of the syllables (full keyboard) or their digits (9-key).
func (u *userDict) phrases(input string, t9 bool) []userWord {
	input = strings.ReplaceAll(input, "'", "")
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	var out []userWord
	for _, w := range u.Words {
		if !strings.Contains(w.Pinyin, " ") {
			continue
		}
		if t9 && w.digits == input || !t9 && w.spelt == input {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Count > out[b].Count })
	return out
}

// english are the English words the user typed whose 9-key digits are
// code, most used first.
func (u *userDict) english(code string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	var hits []userWord
	for _, w := range u.Words {
		if w.Pinyin == "" && w.digits == code {
			hits = append(hits, w)
		}
	}
	sort.SliceStable(hits, func(a, b int) bool { return hits[a].Count > hits[b].Count })
	out := make([]string, len(hits))
	for i, w := range hits {
		out[i] = w.Word
	}
	return out
}

func (u *userDict) next(prev string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reopen()
	return append([]string(nil), u.Next[strings.ToLower(prev)]...)
}

// rank puts candidates the user picked before first, most picked first,
// keeping the dictionary's order otherwise.
func (u *userDict) rank(cs []Candidate) {
	n := make([]int, len(cs))
	for i, c := range cs {
		n[i] = u.count(c.Text, strings.ReplaceAll(c.Pinyin, "'", " "))
	}
	idx := make([]int, len(cs))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return n[idx[a]] > n[idx[b]] })
	out := make([]Candidate, len(cs))
	for i, k := range idx {
		out[i] = cs[k]
	}
	copy(cs, out)
}
