package ime

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/statefile"
)

// The user dictionary (adaptive ranking and learnt words): words the user
// picks rise in the candidates, phrases picked in pieces (zhongguo then
// yinhang for zhongguoyinhang) are learnt as one, and English words learn
// what usually follows them (next-word prediction from the user's own
// typing). It lives in a file the shell keeps in its state; nothing leaves
// the device.

const (
	maxUserWords = 5000
	maxNext      = 2000
	syncEvery    = time.Minute
)

type userWord struct {
	Word   string `json:"w"`
	Pinyin string `json:"p,omitempty"` // syllables separated by spaces; "" for English
	Count  int    `json:"n"`
	Last   int64  `json:"t"`
}

type userDict struct {
	mu    sync.Mutex
	path  string
	Words []userWord          `json:"words"`
	Next  map[string][]string `json:"next"` // English word -> recent followers, newest first
	dirty bool
	// synced: when the dictionary's last write with statefile.WriteKeep
	// began.
	synced time.Time
	// writing is closed when the writer is done; nil while none runs.
	writing chan struct{}
}

func openUser(path string) *userDict {
	u := &userDict{path: path, Next: map[string][]string{}}
	bak, err := statefile.ReadJSON(path, u)
	switch {
	case bak:
		log.Printf("ime: %s: damaged, read from its copy", path)
	case errors.Is(err, statefile.ErrDamaged):
		log.Printf("ime: %s: %v; starting with an empty user dictionary", path, err)
	}
	if u.Next == nil {
		u.Next = map[string][]string{}
	}
	return u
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
	if u.path == "" {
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
	now := time.Now().Unix()
	for i := range u.Words {
		if u.Words[i].Word == word && u.Words[i].Pinyin == pinyin {
			u.Words[i].Count++
			u.Words[i].Last = now
			u.dirty = true
			u.save()
			return
		}
	}
	u.Words = append(u.Words, userWord{Word: word, Pinyin: pinyin, Count: 1, Last: now})
	if len(u.Words) > maxUserWords {
		// Forget the least used, oldest first.
		sort.Slice(u.Words, func(a, b int) bool {
			if u.Words[a].Count != u.Words[b].Count {
				return u.Words[a].Count > u.Words[b].Count
			}
			return u.Words[a].Last > u.Words[b].Last
		})
		u.Words = u.Words[:maxUserWords]
	}
	u.dirty = true
	u.save()
}

// followed records that next was typed right after prev (English).
func (u *userDict) followed(prev, next string) {
	prev, next = strings.ToLower(prev), strings.ToLower(next)
	if prev == "" || next == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	list := []string{next}
	for _, w := range u.Next[prev] {
		if w != next && len(list) < 5 {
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

func (u *userDict) count(word, pinyin string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, w := range u.Words {
		if w.Word == word && w.Pinyin == pinyin {
			return w.Count
		}
	}
	return 0
}

// phrases are learnt Chinese words whose whole reading the input spells:
// the letters of the syllables (full keyboard) or their digits (9-key).
func (u *userDict) phrases(input string, t9 bool) []userWord {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []userWord
	for _, w := range u.Words {
		if w.Pinyin == "" || !strings.Contains(w.Pinyin, " ") {
			continue
		}
		key := strings.ReplaceAll(w.Pinyin, " ", "")
		if t9 {
			key = T9(key)
		}
		if key == strings.ReplaceAll(input, "'", "") {
			out = append(out, w)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Count > out[b].Count })
	return out
}

func (u *userDict) next(prev string) []string {
	u.mu.Lock()
	defer u.mu.Unlock()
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
