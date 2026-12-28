package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// webFuzzKinds are what a line that is not a message as it is may pick:
// the messages the Shell reads from the web process, then what else a web
// process can do: end (an empty message, which the Shell takes as its
// end), plant (leave a file, link, FIFO or folder in its data directory),
// poke (write into, or shrink, the last memfd it handed over).
var webFuzzKinds = []string{"surface", "frame", "state", "call", "dialog", "menu", "refused", "blocked", "found",
	"download", "choose-file", "cleared", "sites", "forgot", "end", "plant", "poke"}

// What a message may carry: nothing, a surface of the view's size sealed
// as phone-webview seals it, the same unsealed, a sealed memfd whose
// header overflows the size, two memfds.
const (
	webFuzzNoFile = iota
	webFuzzSurface
	webFuzzUnsealed
	webFuzzHuge
	webFuzzTwo
	webFuzzFiles
)

const (
	webFuzzLines = 64
	webFuzzInput = 256 << 10
	// webFuzzAnswer bounds the wait for every answer once the user has
	// said no to whatever the page asked.
	webFuzzAnswer = 10 * time.Second
	// What an input may allocate, the Shell started for it included.
	webFuzzAlloc        = 256 << 20
	webFuzzAllocPerLine = 16 << 20
	// webFuzzRead is the most of a message the Shell reads (webProc.read).
	webFuzzRead = 1 << 16
)

// webFuzzSecret is the Shell's own file behind the links a line plants.
const webFuzzSecret = "the Shell's secret"

// webFuzzPick is a line picking kind, carrying file, with obj its JSON
// object (nil for none) or, as a string, its one argument.
func webFuzzPick(kind string, file int, obj any) string {
	i := slices.Index(webFuzzKinds, kind) + file*len(webFuzzKinds)
	for i == '\n' || i == '\r' || i == '{' {
		i += len(webFuzzKinds) * webFuzzFiles
	}
	b := []byte{byte(i)}
	switch o := obj.(type) {
	case nil:
	case string:
		b = append(b, o...)
	default:
		raw, _ := json.Marshal(o)
		b = append(b, raw...)
	}
	return string(b)
}

func webFuzzSeed(f *testing.F, lines ...string) {
	f.Add([]byte(strings.Join(lines, "\n")))
}

// webFuzzRun is one input: its Shell, app, view and web process, the
// Shell's own file and a folder outside the web data directory, the
// answers the web process got.
type webFuzzRun struct {
	*webRig
	t       *testing.T
	secret  string
	outside string
	last    *os.File // a copy of the last memfd handed over (poke)
	ended   bool     // an end was sent: nothing after it is read

	mu   sync.Mutex
	want map[string]int // "<answer> <id>": the answers owed
	got  map[string]int
}

// answers: the answer each message the web process sends is owed, by
// the id it carries.
var webFuzzAnswers = map[string]string{"call": "reply", "dialog": "answer", "menu": "choose", "choose-file": "files"}

// FuzzWebMsg is what a web process (phone-webview, perhaps taken over by
// a page) does to the Shell: messages on the control socket, some with
// descriptors, and files left in the web data directory it owns, while an
// app shows one of its pages. The Shell does not panic, answers every
// call, dialog, menu and file field once the user has said no (or picked
// the first file), keeps its loop coming round, keeps only surfaces whose
// size is sealed, closes every descriptor it does not keep, takes no file
// from outside the web data directory, writes none outside it, and
// allocates within a bound. A frame drawn for a renderer without shared
// memory then reads what surface it kept.
func FuzzWebMsg(f *testing.F) {
	if os.Geteuid() == 0 {
		f.Skip("as root the Shell drives the host's network, clock and radios")
	}
	f.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path=/nonexistent")
	for _, v := range []string{"PHONE_SIM_RADIOS", "PHONE_APP_SCOPES", "PHONE_WEBVIEW"} {
		f.Setenv(v, "")
	}
	f.Setenv("TMPDIR", f.TempDir())
	inputsEnded(f)
	pick := webFuzzPick
	state := map[string]any{"url": "https://example.com/a", "title": "A", "loading": false, "can_back": true, "zoom": 1.25, "origin": "https://example.com"}
	webFuzzSeed(f, pick("surface", webFuzzSurface, nil), pick("frame", 0, map[string]any{"seq": 1}), pick("state", 0, state),
		`{"t":"state","view":1,"url":"https://bing.com/","title":"bing.com","error":"No network"}`,
		pick("found", 0, map[string]any{"count": 3}), pick("found", 0, map[string]any{"count": 0}), pick("refused", 0, nil),
		pick("blocked", 0, map[string]any{"uri": "https://ads.example/"}), pick("cleared", 0, map[string]any{"ok": true}),
		pick("forgot", 0, map[string]any{"name": "example.com", "ok": true}), pick("forgot", 0, map[string]any{"name": "x", "ok": false}))
	webFuzzSeed(f, pick("dialog", 0, map[string]any{"id": 1, "kind": "alert", "message": "Hello"}),
		pick("dialog", 0, map[string]any{"id": 2, "kind": "confirm", "message": "Leave?"}),
		pick("dialog", 0, map[string]any{"id": 3, "kind": "prompt", "message": "Name?", "default": "Ann"}),
		pick("dialog", 0, map[string]any{"id": 4, "kind": "prompt", "message": "Again?"}),
		pick("dialog", 0, map[string]any{"id": 5, "kind": "beforeunload"}), pick("dialog", 0, map[string]any{"id": 6, "kind": "print"}),
		pick("menu", 0, map[string]any{"id": 7, "items": []webItem{{Label: "Fruit", Group: true}, {Label: "Apple", Enabled: true, Selected: true}, {Label: "Pear"}}}),
		pick("menu", 0, map[string]any{"id": 8}))
	page := "https://example.com"
	webFuzzSeed(f, pick("call", 0, map[string]any{"id": 1, "cap": "clipboard.set", "args": map[string]string{"text": "hi"}, "origin": page}),
		pick("call", 0, map[string]any{"id": 2, "cap": "share.open", "args": map[string]string{"text": "a page"}, "origin": page}),
		pick("call", 0, map[string]any{"id": 3, "cap": "location.get", "origin": page}),
		pick("call", 0, map[string]any{"id": 4, "cap": "auth.confirm@1", "origin": page}),
		pick("call", 0, map[string]any{"id": 5, "cap": "key.sign", "origin": page}),
		pick("call", 0, map[string]any{"id": 6, "cap": "clipboard.set", "origin": "https://evil.example"}),
		pick("state", 0, map[string]any{"url": "https://evil.example/", "origin": page, "provisional": true}),
		pick("call", 0, map[string]any{"id": 7, "cap": "clipboard.set", "origin": page}),
		pick("state", 0, map[string]any{"url": "file:///etc/passwd"}), pick("call", 0, map[string]any{"id": 8, "cap": "clipboard.set"}))
	webFuzzSeed(f, pick("plant", 0, "\x00\x00page.txt"), pick("download", 0, map[string]any{"name": "page.txt", "ok": true}),
		pick("plant", 0, "\x00\x01page.txt"), pick("choose-file", 0, map[string]any{"id": 1, "types": []string{"text/plain"}}),
		pick("choose-file", 0, map[string]any{"id": 2, "types": []string{"image/*"}}),
		pick("download", 0, map[string]any{"name": "../../secret", "ok": true}), pick("download", 0, map[string]any{"name": "x", "ok": false}),
		pick("sites", 0, map[string]any{"sites": []webSite{{Name: "example.com", Types: []string{"cookies", "cache", "nope"}}}}),
		pick("sites", 0, map[string]any{}))
	webFuzzSeed(f, pick("plant", 0, "\x01\x00link.txt"), pick("download", 0, map[string]any{"name": "link.txt", "ok": true}),
		pick("plant", 0, "\x02\x00fifo.txt"), pick("download", 0, map[string]any{"name": "fifo.txt", "ok": true}),
		pick("plant", 0, "\x03\x00dir"), pick("download", 0, map[string]any{"name": "dir", "ok": true}),
		pick("plant", 0, "\x00\x00page.txt"), pick("download", 0, map[string]any{"name": "page.txt", "ok": true}),
		pick("plant", 0, "\x04\x01"), pick("choose-file", 0, map[string]any{"id": 1}),
		pick("plant", 0, "\x04\x00"), pick("plant", 0, "\x00\x00b.txt"), pick("download", 0, map[string]any{"name": "b.txt", "ok": true}))
	webFuzzSeed(f, pick("plant", 0, "\x00\x00page.txt"), pick("download", 0, map[string]any{"name": "page.txt", "ok": true}),
		pick("plant", 0, "\x01\x01page.txt"), pick("choose-file", 0, map[string]any{"id": 1}),
		pick("plant", 0, "\x02\x01page.txt"), pick("choose-file", 0, map[string]any{"id": 2}))
	webFuzzSeed(f, pick("surface", webFuzzUnsealed, nil), pick("poke", 0, ""), pick("frame", 0, map[string]any{"seq": 2}))
	webFuzzSeed(f, pick("surface", webFuzzSurface, nil), pick("frame", 0, map[string]any{"seq": 2}),
		pick("poke", 0, "\x08\xff\xff\xff\xff\xff\xff\xff\xff"), pick("poke", 0, "\x10\x07\x00\x00\x00"), pick("poke", 0, ""))
	webFuzzSeed(f, pick("surface", webFuzzHuge, nil), pick("surface", webFuzzTwo, nil), pick("surface", webFuzzSurface, map[string]any{"w": 1, "h": 1}),
		pick("state", webFuzzSurface, nil), `not json`, pick("frame", webFuzzTwo, nil), pick("surface", webFuzzSurface, nil),
		pick("surface", webFuzzSurface, nil), pick("surface", 0, nil))
	webFuzzSeed(f, pick("dialog", 0, map[string]any{"id": 1, "kind": "confirm", "message": "x"}), pick("end", 0, nil),
		pick("dialog", 0, map[string]any{"id": 2, "kind": "alert"}))
	webFuzzSeed(f, `{"t":"call","view":2,"id":1,"cap":"clipboard.set"}`, `{"t":"dialog","view":1,"id":"x"}`, `{"t":7}`,
		"\x00", "\x05[1,2]", "\x04\"text\"", "\x03null")
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > webFuzzInput {
			return
		}
		fuzzInput(t)
		webFuzzInputRun(t, data)
	})
}

func webFuzzInputRun(t *testing.T, data []byte) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	alloc0 := ms.TotalAlloc
	c := loopCore(t, t.TempDir())
	r := &webFuzzRun{webRig: newWebRig(t, c), t: t, secret: filepath.Join(t.TempDir(), "secret"), outside: t.TempDir(),
		want: map[string]int{}, got: map[string]int{}}
	if err := os.WriteFile(r.secret, []byte(webFuzzSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.unblock)
	memfds := webMemfds(t)
	read := make(chan struct{})
	go r.answers(read)

	lines := 0
	for _, l := range bytes.Split(data, []byte("\n")) {
		if lines == webFuzzLines || r.ended {
			break
		}
		if l = bytes.TrimSuffix(l, []byte("\r")); len(l) > 0 {
			r.line(l)
			lines++
		}
	}
	r.sync(t)
	r.user()
	dev, _ := DeviceByID("bar-t9")
	onLoopIn(t, c, "a frame", func() {
		c.Frame(dev)
		c.WebPainted()
		if wv := r.wv; wv.file != nil {
			if seals, err := unix.FcntlInt(wv.file.Fd(), unix.F_GET_SEALS, 0); err != nil || seals&unix.F_SEAL_SHRINK == 0 {
				t.Errorf("the Shell kept a surface that can shrink")
			}
		}
		for _, f := range c.files.Items {
			if raw, _ := os.ReadFile(c.files.path(f)); bytes.Contains(raw, []byte(webFuzzSecret)) {
				t.Errorf("Files took %q, the Shell's own file", f.Name)
			}
		}
	})
	if raw, _ := os.ReadFile(r.secret); string(raw) != webFuzzSecret {
		t.Errorf("the Shell wrote %q over its own file", raw)
	}
	if ents, _ := os.ReadDir(r.outside); len(ents) > 0 {
		t.Errorf("the Shell wrote outside the web data directory: %v", ents)
	}
	r.end(t)
	<-read
	if r.last != nil {
		r.last.Close()
	}
	if n := webMemfds(t) - memfds; n > 0 {
		t.Errorf("%d descriptors the web process handed over are open in the Shell", n)
	}
	runtime.ReadMemStats(&ms)
	if d, limit := ms.TotalAlloc-alloc0, uint64(webFuzzAlloc+webFuzzAllocPerLine*lines); d > limit {
		t.Errorf("allocated %d MB for %d lines (limit %d MB)", d>>20, lines, limit>>20)
	}
}

// line does what a line of the input stands for.
func (r *webFuzzRun) line(l []byte) {
	if l[0] == '{' {
		r.send(l, webFuzzNoFile)
		return
	}
	kind, file, rest := webFuzzKinds[int(l[0])%len(webFuzzKinds)], int(l[0])/len(webFuzzKinds)%webFuzzFiles, l[1:]
	switch kind {
	case "end":
		r.send(nil, webFuzzNoFile)
		return
	case "plant", "poke":
		// After what the Shell was sent is handled, so that an input
		// runs the same way each time.
		r.sync(r.t)
		if kind == "plant" {
			r.plant(rest)
		} else {
			r.poke(rest)
		}
		return
	}
	m := map[string]any{}
	if json.Unmarshal(rest, &m) != nil || m == nil {
		m = map[string]any{}
		if s := string(rest); s != "" {
			m["message"], m["name"], m["url"], m["title"] = s, s, s, s
		}
	}
	m["t"] = kind
	if _, ok := m["view"]; !ok {
		m["view"] = 1
	}
	if _, ok := m["w"]; !ok && kind == "surface" {
		m["w"], m["h"] = r.size()
	}
	raw, _ := json.Marshal(m)
	r.send(raw, file)
}

// size is the view's size, read on the Shell's loop: a surface of a size
// the Shell asked for changes it there (webMessage).
func (r *webFuzzRun) size() (int, int) {
	var w, h int
	onLoopIn(r.t, r.c, "the view's size", func() { w, h = r.wv.w, r.wv.h })
	return w, h
}

// send writes msg with what file says, and notes the answer it is owed.
func (r *webFuzzRun) send(msg []byte, file int) {
	vw, vh := r.size()
	w, h := uint32(vw), uint32(vh)
	size := webSurfaceBytes(vw, vh)
	var files []*os.File
	switch file {
	case webFuzzSurface:
		files = append(files, webMemfd(r.t, size, w, h, true))
	case webFuzzUnsealed:
		files = append(files, webMemfd(r.t, size, w, h, false))
	case webFuzzHuge:
		files = append(files, webMemfd(r.t, 4096, 1<<32-1, 1<<32-1, true))
	case webFuzzTwo:
		files = append(files, webMemfd(r.t, size, w, h, true), webMemfd(r.t, 4096, 1, 1, false))
	}
	if len(files) > 0 {
		if r.last != nil {
			r.last.Close()
		}
		fd, err := unix.Dup(int(files[0].Fd()))
		if err != nil {
			r.t.Fatal(err)
		}
		r.last = os.NewFile(uintptr(fd), webMemfdName)
	}
	if len(msg) == 0 {
		r.ended = true
	}
	if webSend(r.web, msg, files...) != nil || r.ended || len(files) > 1 {
		return
	}
	var m webMsg
	if json.Unmarshal(msg[:min(len(msg), webFuzzRead)], &m) != nil || m.View != r.wv.id {
		return
	}
	if a := webFuzzAnswers[m.T]; a != "" {
		r.mu.Lock()
		r.want[fmt.Sprint(a, " ", m.ID)]++
		r.mu.Unlock()
	}
}

// plant leaves in the downloads or the uploads folder (rest[1] even or
// odd) a file named rest[2:] that is (rest[0]) a file, a link to the
// Shell's own file, a FIFO, a folder; or makes the folder a link out of
// the web data directory.
func (r *webFuzzRun) plant(rest []byte) {
	if len(rest) < 2 {
		return
	}
	folder := filepath.Join(r.c.webData(r.a), map[bool]string{true: "downloads", false: "uploads"}[rest[1]%2 == 0])
	name := filepath.Base(string(rest[2:]))
	if name == "." || name == ".." || name == "/" {
		name = "a.txt"
	}
	path := filepath.Join(folder, name)
	if rest[0]%5 == 4 {
		_ = os.RemoveAll(folder)
		_ = os.Symlink(r.outside, folder)
		return
	}
	if fi, err := os.Lstat(folder); err == nil && !fi.IsDir() {
		_ = os.Remove(folder)
	}
	_ = os.MkdirAll(folder, 0o700)
	_ = os.RemoveAll(path)
	switch rest[0] % 5 {
	case 0:
		_ = os.WriteFile(path, []byte("from the page"), 0o600)
	case 1:
		_ = os.Symlink(r.secret, path)
	case 2:
		_ = unix.Mkfifo(path, 0o600)
	case 3:
		_ = os.Mkdir(path, 0o700)
	}
}

// poke writes rest[1:] at offset rest[0] of the last memfd handed over, or
// with nothing to write tries to shrink it to its header.
func (r *webFuzzRun) poke(rest []byte) {
	if r.last == nil {
		return
	}
	if len(rest) == 0 {
		_ = r.last.Truncate(16)
		return
	}
	_, _ = r.last.WriteAt(rest[1:], int64(rest[0]))
}

// answers reads what the Shell writes to the web process until it closes.
func (r *webFuzzRun) answers(done chan struct{}) {
	defer close(done)
	buf := make([]byte, webFuzzRead)
	for {
		n, _, _, _, err := r.web.ReadMsgUnix(buf, nil)
		if err != nil {
			return
		}
		var m struct {
			T  string `json:"t"`
			ID int    `json:"id"`
		}
		if json.Unmarshal(buf[:n], &m) != nil {
			r.t.Errorf("the Shell wrote what is not a message: %q", buf[:n])
			continue
		}
		if m.T == "reply" || m.T == "answer" || m.T == "choose" || m.T == "files" {
			r.mu.Lock()
			r.got[fmt.Sprint(m.T, " ", m.ID)]++
			r.mu.Unlock()
		}
	}
}

// user says no to every dialog and menu the page brought up, but picks
// the first file a file field offers, until every answer is in.
func (r *webFuzzRun) user() {
	choose, _, _ := strings.Cut(tr.T("Choose a file · for %s", "\x00"), "\x00")
	for deadline := time.Now().Add(webFuzzAnswer); ; time.Sleep(10 * time.Millisecond) {
		onLoopIn(r.t, r.c, "the page's dialogs", func() {
			if r.c.prompt != nil {
				r.c.endPrompt(false, "")
			}
			if n := len(r.c.overlays); n > 0 {
				if m, ok := r.c.overlays[n-1].(*menuOverlay); ok && strings.HasPrefix(m.title, choose) && len(m.entries) > 0 {
					r.c.popOverlay(m)
					m.entries[0].run()
				} else {
					r.c.Key(Named(KeyEsc))
				}
			}
		})
		r.mu.Lock()
		var missing, twice []string
		for k, n := range r.want {
			if r.got[k] < n {
				missing = append(missing, k)
			}
		}
		for k, n := range r.got {
			if n > r.want[k] {
				twice = append(twice, k)
			}
		}
		r.mu.Unlock()
		if len(twice) > 0 {
			r.t.Fatalf("answered more often than asked: %q", twice)
		}
		if len(missing) == 0 || r.ended {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("no answer in %v: %q", webFuzzAnswer, missing)
		}
	}
}

// unblock lets go of whatever opened a planted FIFO and waits.
func (r *webFuzzRun) unblock() {
	_ = filepath.WalkDir(r.c.webData(r.a), func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type()&os.ModeNamedPipe != 0 {
			if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
				f.Close()
			}
		}
		return nil
	})
}
