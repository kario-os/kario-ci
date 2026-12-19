package shell

import (
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/ui"
)

// fakeWebview is the browser's phone-webview on its control socket: what
// the Shell sends it comes into got, a ring with the descriptor it carried.
type fakeWebview struct {
	conn *net.UnixConn
	got  chan webRingMsg
}

type webRingMsg struct {
	T     string `json:"t"`
	View  int    `json:"view"`
	ID    int    `json:"id"`
	Error string `json:"error"`
	ring  *os.File
}

func (w *fakeWebview) send(t *testing.T, m map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(m)
	if _, err := w.conn.Write(raw); err != nil {
		t.Fatal(err)
	}
}

func (w *fakeWebview) read() {
	defer close(w.got)
	buf, oob := make([]byte, 1<<16), make([]byte, syscall.CmsgSpace(4*4))
	for {
		n, oobn, _, _, err := w.conn.ReadMsgUnix(buf, oob)
		if err != nil {
			return
		}
		var m webRingMsg
		files := receivedFiles(oob[:oobn])
		if json.Unmarshal(buf[:n], &m) != nil || len(files) > 1 {
			closeFiles(files)
			continue
		}
		if len(files) == 1 {
			m.ring = files[0]
		}
		w.got <- m
	}
}

// webSoundJobs runs the loop's jobs until done says so, looking again
// every few milliseconds as the Shell's words reach phone-webview off it.
func webSoundJobs(t *testing.T, c *Core, done func() bool, what string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for !done() {
		select {
		case job := <-c.ev:
			job()
		case <-time.After(5 * time.Millisecond):
		case <-deadline:
			t.Fatal(what)
		}
	}
}

// next is the next thing the Shell sends phone-webview.
func (w *fakeWebview) next(t *testing.T, c *Core) webRingMsg {
	t.Helper()
	var m webRingMsg
	got := false
	webSoundJobs(t, c, func() bool {
		select {
		case m, got = <-w.got:
			if !got {
				t.Fatal("the Shell closed phone-webview's socket")
			}
		default:
		}
		return got
	}, "the Shell sent phone-webview nothing")
	if m.ring != nil {
		t.Cleanup(func() { m.ring.Close() })
	}
	return m
}

// webSoundCore is subscribedCore with the browser's web process, its view
// 1 showing a page of origin, and phone-webview at the other end of the
// process's control socket.
func webSoundCore(t *testing.T, f *lateRequests, origin string) (*Core, *webProc, *webView, *fakeWebview) {
	t.Helper()
	c := subscribedCore(t, f)
	c.webprocs, c.webviews, c.webCrashes = map[string]*webProc{}, map[string]*webView{}, map[string][]time.Time{}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conns := make([]*net.UnixConn, 2)
	for i, name := range []string{"ctl", "webview"} {
		f := os.NewFile(uintptr(fds[i]), name)
		nc, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = nc.(*net.UnixConn)
		t.Cleanup(func() { nc.Close() })
	}
	p := &webProc{app: &App{M: &Manifest{ID: appBrowser, Name: "Browser"}, running: true}, ctl: conns[0]}
	wv := &webView{proc: p, id: 1, key: appBrowser + "/page/web", url: origin + "/", origin: origin}
	c.webprocs[appBrowser], c.webviews[wv.key] = p, wv
	w := &fakeWebview{conn: conns[1], got: make(chan webRingMsg, 8)}
	go w.read()
	go p.read(c)
	return c, p, wv, w
}

// webSoundStream is the stream the Shell keeps for the browser's page.
func webSoundStream(c *Core) (audio.Stream, bool) {
	for _, s := range c.streams {
		if s.App == appBrowser {
			return s, true
		}
	}
	return audio.Stream{}, false
}

// stopped waits for audiod to have been asked to stop the stream.
func stopped(t *testing.T, c *Core, f *lateRequests, id string) {
	t.Helper()
	webSoundJobs(t, c, func() bool { return f.state(id) == ui.PlayEnded }, "the page's stream "+id+" was not stopped")
	if got := f.requests(t, 0); !slices.Contains(got, "stop "+id) {
		t.Errorf("audiod got %q, want stop %s", got, id)
	}
}

// openWebSound has the page ask for a ring and checks the stream audiod
// opened for it and the ring the Shell hands phone-webview.
func openWebSound(t *testing.T, c *Core, f *lateRequests, w *fakeWebview, site string) audio.Stream {
	t.Helper()
	w.send(t, map[string]any{"t": "sound", "view": 1, "id": 1, "origin": "https://" + site})
	m := w.next(t, c)
	if m.T != "ring" || m.View != 1 || m.ID != 1 || m.Error != "" || m.ring == nil {
		t.Fatalf("phone-webview got %+v (a ring: %v), want the ring of sound 1", m, m.ring != nil)
	}
	s, ok := webSoundStream(c)
	if !ok {
		t.Fatalf("the Shell keeps no stream of the browser's: %v", c.streams)
	}
	if s.Name != site || s.Category != audio.Media {
		t.Errorf("the page's stream is %s, want a media stream named %s", streamName(s), site)
	}
	if got := f.requests(t, 1); !slices.Contains(got, "open "+site) {
		t.Errorf("audiod got %q, want open %s", got, site)
	}
	link, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(m.ring.Fd())))
	if !strings.HasPrefix(link, "/memfd:"+s.ID+" ") {
		t.Errorf("phone-webview got %s, want the ring audiod made for %s", link, s.ID)
	}
	return s
}

// A page's sound: phone-webview's "sound" has audiod open a media stream
// in the browser's name, named for the page's site, and the Shell hands
// phone-webview audiod's ring. The stream takes the media focus from the
// music as an app's does, the media controls name the site with the app
// beside it, and phone-webview's "sound-close" stops it once what is left
// in the ring has had time to play.
func TestWebSoundOpenAndClose(t *testing.T) {
	music := audio.Stream{ID: "a1.run1", App: "com.phone.music", Name: "Dawn", Category: audio.Media, State: ui.PlayPlaying}
	f := &lateRequests{run: "run1", streams: map[string]audio.Stream{music.ID: music}, rings: map[string]*audio.RingBuf{}}
	c, p, _, w := webSoundCore(t, f, "https://tunes.example")
	s := openWebSound(t, c, f, w, "tunes.example")
	if got := f.state(music.ID); got != ui.PlayEnded {
		t.Errorf("the music is %q at audiod, want it ended by the page's sound", got)
	}
	if got, want := c.mediaTitle(s), tr.T("%s (%s)", "tunes.example", "Browser"); got != want {
		t.Errorf("the media controls name the page's sound %q, want %q", got, want)
	}
	if got := c.mediaTitle(music); got != "Dawn" {
		t.Errorf("the media controls name the music %q", got)
	}
	closed := time.Now()
	w.send(t, map[string]any{"t": "sound-close", "view": 1, "id": 1})
	stopped(t, c, f, s.ID)
	if waited := time.Since(closed); waited < webSoundDrain {
		t.Errorf("the stream stopped %v after sound-close, want the ring's rest played first (%v)", waited, webSoundDrain)
	}
	if len(p.sounds) != 0 {
		t.Errorf("the web process still has sounds %v", p.sounds)
	}
}

// A page's sound ends with its web process (or its app, or the page shown
// leaving for another site's), whether audiod opened the stream yet or not.
func TestWebSoundEndsWithItsPage(t *testing.T) {
	for _, tc := range []struct {
		name string
		late bool // the process ends before audiod opens the stream
		end  func(t *testing.T, c *Core, p *webProc, w *fakeWebview)
	}{
		{name: "web process ended", end: func(t *testing.T, c *Core, p *webProc, w *fakeWebview) { w.conn.Close() }},
		{name: "web process ended before audiod answered", late: true, end: func(t *testing.T, c *Core, p *webProc, w *fakeWebview) { w.conn.Close() }},
		{name: "app ended", end: func(t *testing.T, c *Core, p *webProc, w *fakeWebview) {
			p.cmd = &exec.Cmd{}
			c.endWebProc(p.app)
		}},
		{name: "another site's page", end: func(t *testing.T, c *Core, p *webProc, w *fakeWebview) {
			w.send(t, map[string]any{"t": "state", "view": 1, "url": "https://tunes.example/", "origin": "https://other.example"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &lateRequests{run: "run1", streams: map[string]audio.Stream{}, rings: map[string]*audio.RingBuf{}}
			if tc.late {
				f.late = "open tunes.example"
			}
			c, p, _, w := webSoundCore(t, f, "https://tunes.example")
			if tc.late {
				w.send(t, map[string]any{"t": "sound", "view": 1, "id": 1, "origin": "https://tunes.example"})
				webSoundJobs(t, c, func() bool { return len(p.sounds) == 1 }, "the Shell did not take the page's sound")
				tc.end(t, c, p, w)
				webSoundJobs(t, c, func() bool { return p.ended }, "the Shell did not see the web process end")
				f.requests(t, 1)
				id := "a1.run1"
				stopped(t, c, f, id)
				return
			}
			s := openWebSound(t, c, f, w, "tunes.example")
			tc.end(t, c, p, w)
			stopped(t, c, f, s.ID)
			if len(p.sounds) != 0 {
				t.Errorf("the web process still has sounds %v", p.sounds)
			}
		})
	}
}

// A sound the Shell cannot give the page a stream for is refused with a
// reason, and audiod is asked nothing.
func TestWebSoundRefused(t *testing.T) {
	browser := func(n int) audio.Stream {
		return audio.Stream{ID: "a" + strconv.Itoa(n) + ".run1", App: appBrowser, Name: "game", Category: audio.Media, State: ui.PlayPaused}
	}
	for _, tc := range []struct {
		name, origin string // origin: the view's
		msg          map[string]any
		streams      []audio.Stream
		want         string
	}{
		{"no such view", "https://tunes.example", map[string]any{"view": 7, "id": 1, "origin": "https://tunes.example"}, nil, "no such view"},
		{"no number", "https://tunes.example", map[string]any{"view": 1, "id": 0, "origin": "https://tunes.example"}, nil, "not a new sound"},
		{"another origin", "https://tunes.example", map[string]any{"view": 1, "id": 1, "origin": "https://ads.example"}, nil, "not from the page shown"},
		{"not a site", "", map[string]any{"view": 1, "id": 1, "origin": ""}, nil, "not a web site's page"},
		{"a file", "file://", map[string]any{"view": 1, "id": 1, "origin": "file://"}, nil, "not a web site's page"},
		{"too many", "https://tunes.example", map[string]any{"view": 1, "id": 1, "origin": "https://tunes.example"},
			[]audio.Stream{browser(1), browser(2), browser(3), browser(4)}, "too many audio streams (at most 4)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &lateRequests{run: "run1", streams: map[string]audio.Stream{}, rings: map[string]*audio.RingBuf{}}
			for _, s := range tc.streams {
				f.streams[s.ID] = s
			}
			c, p, _, w := webSoundCore(t, f, tc.origin)
			tc.msg["t"] = "sound"
			w.send(t, tc.msg)
			m := w.next(t, c)
			if m.T != "ring" || m.ID != tc.msg["id"] || m.Error != tc.want || m.ring != nil {
				t.Errorf("phone-webview got %+v (a ring: %v), want refused: %s", m, m.ring != nil, tc.want)
			}
			if got := f.requests(t, 0); len(got) != 0 {
				t.Errorf("audiod got %q", got)
			}
			if len(p.sounds) != 0 {
				t.Errorf("the web process has sounds %v", p.sounds)
			}
		})
	}
}

// A second sound under a number already taken is refused; the first plays
// on.
func TestWebSoundNumberTaken(t *testing.T) {
	f := &lateRequests{run: "run1", streams: map[string]audio.Stream{}, rings: map[string]*audio.RingBuf{}}
	c, p, _, w := webSoundCore(t, f, "https://tunes.example")
	s := openWebSound(t, c, f, w, "tunes.example")
	w.send(t, map[string]any{"t": "sound", "view": 1, "id": 1, "origin": "https://tunes.example"})
	if m := w.next(t, c); m.Error != "not a new sound" {
		t.Errorf("phone-webview got %+v, want refused", m)
	}
	if got := f.state(s.ID); got != ui.PlayPlaying || p.sounds[1] == nil {
		t.Errorf("the first sound is %q at audiod (kept: %v), want it playing on", got, p.sounds[1] != nil)
	}
}

// The selftest's Shell runs a phone-audiod of its own (the emulator's
// too), which logs to the run directory and not to the journal: web-sound
// finds the stream's end there.
func TestWebSoundStepReadsTheShellsAudiodLog(t *testing.T) {
	r := &Runner{C: snapCore(t), Out: &strings.Builder{}}
	head := `stream a3.run1 of ` + appBrowser + ` (media, "tunes.example") ended: `
	const end = "of sound read from its ring"
	log := "2026/12/17 10:00:00 phone-audiod: stream a2.run1 of com.phone.music (media, \"x\") ended: 900 ms " + end + "\n" +
		"2026/12/17 10:00:01 phone-audiod: " + head + "1000 ms " + end + "\n"
	if err := os.WriteFile(filepath.Join(r.C.cfg.RunDir, "phone-audiod.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if line, err := r.audiodLogged(head, end); err != nil || !strings.HasSuffix(line, head+"1000 ms "+end) {
		t.Errorf("the stream's end: %q, %v", line, err)
	}
	if line, err := r.audiodLogged("stream a4.run1 ", end); line != "" || err != nil {
		t.Errorf("a stream that did not end: %q, %v", line, err)
	}
}
