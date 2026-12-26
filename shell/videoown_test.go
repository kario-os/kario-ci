package shell

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// ownMediad is mediad's side of a player of an app's own video: what the
// open and the controls brought, and the news player.wait gives once.
type ownMediad struct {
	mu     sync.Mutex
	opened map[string]any
	video  string // what the file the open carried holds
	ranges []string
	closed chan struct{}
}

func (m *ownMediad) handle(method string, params json.RawMessage, files []*os.File) (any, error) {
	defer closeFiles(files)
	var p map[string]any
	_ = json.Unmarshal(params, &p)
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case svc.MediaPlayerOpen:
		m.opened = p
		if len(files) > 0 {
			raw, _ := io.ReadAll(files[0])
			m.video = string(raw)
		}
		return ui.VideoState{Player: "play1", Stream: "play1", State: ui.PlayPlaying, W: 160, H: 90}, nil
	case svc.MediaPlayerControl:
		if p["op"] == ui.OpRanges {
			raw, _ := json.Marshal(p["ranges"])
			m.ranges = append(m.ranges, string(raw))
		}
		return ui.VideoState{Player: "play1", Stream: "play1", State: ui.PlayPlaying}, nil
	case svc.MediaPlayerWait:
		if p["seen"].(float64) == 0 {
			need := int64(122811)
			return map[string]any{"player": "play1", "stream": "play1", "state": ui.PlayBuffering, "need": need, "version": 1}, nil
		}
		m.mu.Unlock()
		<-m.closed
		m.mu.Lock()
		return nil, errors.New("no such player")
	case svc.MediaPlayerClose:
		return map[string]bool{"closed": true}, nil
	}
	return nil, errors.New("not asked")
}

// An app hands the system its own video with video.open: the file goes
// to mediad with the length and the ranges that have arrived, mediad's
// news (buffering, the byte it needs) comes to the app as a video event,
// and the ranges the app says later go to mediad. Files an app sends with
// any other message are closed: the Shell holds none of them.
func TestVideoOwnFileThroughTheConnection(t *testing.T) {
	c, a, rd, app := anrRig(t)
	m := &ownMediad{closed: make(chan struct{})}
	t.Cleanup(func() { close(m.closed) })
	go wire.ServeFiles(filepath.Join(c.cfg.RunDir, svc.MediadSock), m.handle)
	go wire.Serve(filepath.Join(c.cfg.RunDir, svc.AudiodSock), refuseAll("audiod: 32 streams open"))
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.MediadSock))
	waitSock(t, filepath.Join(c.cfg.RunDir, svc.AudiodSock))
	path := filepath.Join(t.TempDir(), "video")
	if err := os.WriteFile(path, []byte("the app's own video"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sent, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	send := func(line string, files ...*os.File) {
		t.Helper()
		fds := make([]int, len(files))
		for i, f := range files {
			fds[i] = int(f.Fd())
		}
		var oob []byte
		if len(fds) > 0 {
			oob = unix.UnixRights(fds...)
		}
		if err := unix.Sendmsg(int(app.Fd()), []byte(line+"\n"), oob, nil, 0); err != nil {
			t.Fatal(err)
		}
	}
	next := func(match func(ui.Msg) bool) ui.Msg {
		t.Helper()
		_ = app.SetReadDeadline(time.Now().Add(10 * time.Second))
		for {
			line, err := rd.ReadBytes('\n')
			if err != nil {
				t.Fatalf("waiting for the Shell: %v", err)
			}
			var msg ui.Msg
			if json.Unmarshal(line, &msg) == nil && match(msg) {
				return msg
			}
		}
	}
	answer := func(req int) ui.Msg {
		t.Helper()
		return next(func(msg ui.Msg) bool { return msg.T == ui.MsgRes && msg.Req == req })
	}
	before := fdsOnFile(t, sent)
	for i := 1; i <= 20; i++ {
		send(`{"t":"req","req":`+strconv.Itoa(i)+`,"cap":"locale.get","args":{},"fds":3}`, f, f, f)
	}
	send(`{"t":"req","req":40,"cap":"locale.get","args":{}}`)
	answer(40)
	if n := fdsOnFile(t, sent) - before; n > 0 {
		t.Fatalf("the Shell holds %d descriptors of the file sent with other requests", n)
	}
	send(`{"t":"req","req":41,"cap":"video.open","args":{"size":19,"ranges":[[0,19]]},"fds":1}`, f)
	if res := answer(41); !res.OK || !strings.Contains(string(res.Data), `"player":"play1"`) {
		t.Fatalf("video.open: %+v", res)
	}
	m.mu.Lock()
	opened, video := m.opened, m.video
	m.mu.Unlock()
	if video != "the app's own video" || opened["size"] != float64(19) || opened["title"] != "Slow" {
		t.Fatalf("mediad got %q and %v", video, opened)
	}
	ev := next(func(msg ui.Msg) bool { return msg.T == ui.MsgEvent && msg.Event == ui.EventVideo })
	var st ui.VideoState
	if err := json.Unmarshal([]byte(ev.Value), &st); err != nil || st.State != ui.PlayBuffering || st.Need == nil || *st.Need != 122811 || st.Player != "play1" {
		t.Fatalf("the video event: %q", ev.Value)
	}
	send(`{"t":"req","req":42,"cap":"video.control","args":{"player":"play1","op":"ranges","ranges":[[0,10],[12,19]]}}`)
	if res := answer(42); !res.OK {
		t.Fatalf("ranges: %+v", res)
	}
	m.mu.Lock()
	ranges := m.ranges
	m.mu.Unlock()
	if len(ranges) != 1 || ranges[0] != "[[0,10],[12,19]]" {
		t.Fatalf("mediad got the ranges %q", ranges)
	}
	_ = c.onLoop(func() error {
		if p := c.players["play1"]; p == nil || !p.own || p.app != a {
			t.Errorf("the Shell's player: %+v", p)
		}
		return nil
	})
}

// What the Shell refuses before it asks mediad, closing the file: the
// app's own video needs a regular file open for reading, its length, and
// not a library video as well; ranges are for its own video only.
func TestVideoOwnFileRefused(t *testing.T) {
	vt := newVideoOpenTest(t, openingMediad("not asked"), refuseAll("audiod: 32 streams open"))
	dir := t.TempDir()
	path := filepath.Join(dir, "video")
	if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := func(flag int) *os.File {
		f, err := os.OpenFile(path, flag, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	video, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := w.Stat()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		file *os.File
		args ui.VideoArgs
		why  string
	}{
		{"no file", nil, ui.VideoArgs{Size: 5}, "no file"},
		{"write only", open(os.O_WRONLY), ui.VideoArgs{Size: 5}, "not open for reading"},
		{"a pipe", r, ui.VideoArgs{Size: 5}, "not a regular file"},
		{"no size", open(os.O_RDONLY), ui.VideoArgs{}, "size is"},
		{"and a library video", open(os.O_RDONLY), ui.VideoArgs{Media: ui.MediaPrefix + vt.it.ID, Size: 5}, "not both"},
		{"too many ranges", open(os.O_RDONLY), ui.VideoArgs{Size: 5, Ranges: make([][2]int64, ui.VideoMaxRanges+1)}, "ranges"},
	}
	for _, c := range cases {
		var got error
		answered := false
		vt.a.reqFile = c.file
		vt.c.openVideo(vt.a, c.args, func(_ any, err error) { got, answered = err, true })
		vt.pump("the answer to "+c.name, func() bool { return answered })
		if got == nil || !strings.Contains(got.Error(), c.why) {
			t.Errorf("%s: %v, want %q", c.name, got, c.why)
		}
	}
	if n := fdsOnFile(t, video); n > 0 {
		t.Errorf("refused opens left %d descriptors of the video open", n)
	}
	if n := fdsOnFile(t, pipe) - 1; n > 0 {
		t.Errorf("a refused open left the pipe's read end open (%d descriptors on the pipe besides the test's write end)", n)
	}
	if len(vt.c.players) != 0 {
		t.Fatalf("refused opens left players: %v", vt.c.players)
	}
	p := &videoPlayer{id: "play1", app: vt.a, media: vt.it.ID, opened: time.Now()}
	vt.c.players[p.id] = p
	var got error
	answered := false
	vt.c.controlVideo(vt.a, ui.VideoArgs{Player: p.id, Op: ui.OpRanges, Ranges: [][2]int64{{0, 5}}}, func(_ any, err error) { got, answered = err, true })
	vt.pump("the answer to ranges", func() bool { return answered })
	if got == nil || !strings.Contains(got.Error(), "own video") {
		t.Fatalf("ranges of a library video: %v", got)
	}
}

// fdsOnFile counts this process's descriptors open on the file fi is of,
// whatever else the process opens and closes meanwhile: a copy received
// over a socket is on the same inode, and so are both ends of a pipe.
func fdsOnFile(t *testing.T, fi os.FileInfo) int {
	t.Helper()
	want := fi.Sys().(*syscall.Stat_t)
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		var st syscall.Stat_t
		if syscall.Stat(filepath.Join("/proc/self/fd", e.Name()), &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			n++
		}
	}
	return n
}
