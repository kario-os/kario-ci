package shell

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/media"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// What the web process (phone-webview, perhaps taken over by a page) can
// do to the Shell: its messages and the files they carry (webview.go),
// and what it leaves in the web data directory it owns (webbrowse.go).

// webMemfdName names the memfds the tests hand over, so that those the
// Shell keeps open can be told from all else (webMemfds).
const webMemfdName = "webfuzz"

// webPair is the control socket: the Shell's end and the web process's.
func webPair(t testing.TB) (shell, web *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	conn := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "webview-ctl")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	shell, web = conn(fds[0]), conn(fds[1])
	t.Cleanup(func() { shell.Close(); web.Close() })
	return shell, web
}

// webMemfd is a memfd of size bytes whose header says w×h, its size
// sealed or not, as a web process may hand one over.
func webMemfd(t testing.TB, size int, w, h uint32, seal bool) *os.File {
	t.Helper()
	f, err := surfaceMemfd(webMemfdName, size, w, h, seal)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// surfaceMemfd is webMemfd named name, failing with an error.
func surfaceMemfd(name string, size int, w, h uint32, seal bool) (*os.File, error) {
	fd, err := unix.MemfdCreate(name, unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	head := make([]byte, 16)
	copy(head, media.SurfaceMagic)
	binary.LittleEndian.PutUint32(head[8:], w)
	binary.LittleEndian.PutUint32(head[12:], h)
	err = f.Truncate(int64(size))
	if err == nil {
		_, err = f.WriteAt(head, 0)
	}
	if err == nil && seal {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_SEAL)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// webSurfaceBytes is the size of a w×h surface (media/surface.go).
func webSurfaceBytes(w, h int) int { return 32 + 2*w*h*3 }

// webMemfds counts this process's open descriptors of webMemfd's memfds.
func webMemfds(t testing.TB) int { return namedMemfds(t, webMemfdName) }

// namedMemfds counts this process's open descriptors of memfds named name.
func namedMemfds(t testing.TB, name string) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		if l, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && strings.HasPrefix(l, "/memfd:"+name+" ") {
			n++
		}
	}
	return n
}

// webSend writes msg as the web process does, with files, and closes the
// files (the Shell has its own copies).
func webSend(web *net.UnixConn, msg []byte, files ...*os.File) error {
	var oob []byte
	if len(files) > 0 {
		fds := make([]int, len(files))
		for i, f := range files {
			fds[i] = int(f.Fd())
		}
		oob = syscall.UnixRights(fds...)
	}
	_, _, err := web.WriteMsgUnix(msg, oob, nil)
	for _, f := range files {
		f.Close()
	}
	return err
}

// webRig is an app showing one web node in front and its web process,
// whose messages the Shell reads (webProc.read) from web.
type webRig struct {
	c   *Core
	a   *App
	p   *webProc
	wv  *webView
	web *net.UnixConn
}

func newWebRig(t testing.TB, c *Core) *webRig {
	t.Helper()
	shell, web := webPair(t)
	r := &webRig{c: c, web: web}
	_ = c.onLoop(func() error {
		r.a = webPage(c, "https://example.com/")
		r.p = &webProc{app: r.a, cmd: &exec.Cmd{}, ctl: shell}
		c.webprocs[r.a.M.ID] = r.p
		key := webKey(r.a, r.a.top(), &r.a.top().S.Body[0])
		r.wv = &webView{proc: r.p, id: 1, key: key, src: "https://example.com/", url: "https://example.com/", origin: "https://example.com",
			loading: true, visible: true}
		r.wv.w, r.wv.h, r.wv.scale = c.webSize()
		c.webviews[key] = r.wv
		return os.MkdirAll(c.webData(r.a), 0o700)
	})
	go r.p.read(c)
	return r
}

// webSeen is the frame number that tells the web process's messages
// before it were all handled.
const webSeen = 0xfeed

// sync waits until the Shell has handled every message sent so far (or
// has taken the web process as ended, and may have closed its end).
func (r *webRig) sync(t testing.TB) {
	t.Helper()
	_ = r.c.onLoop(func() error { r.wv.seq = 0; return nil })
	_ = webSend(r.web, []byte(`{"t":"frame","view":1,"seq":65261}`))
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var done bool
		_ = r.c.onLoop(func() error {
			done = r.wv.seq == webSeen || r.p.ended
			return nil
		})
		if done {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the Shell did not handle the web process's messages in 5 s")
		}
	}
}

// end is the web process ending; it waits until the Shell saw it.
func (r *webRig) end(t testing.TB) {
	t.Helper()
	r.web.Close()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		var ended bool
		_ = r.c.onLoop(func() error { ended = r.p.ended; return nil })
		if ended {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the Shell did not see the web process end in 5 s")
		}
	}
}

// Every descriptor the web process hands over is the Shell's to close
// unless it keeps it: with a message that does not decode, two with one
// message, one with a message for no view or with any but a surface. All
// but the third stayed open, one or two a message, until the Shell ran
// out.
func TestWebMessageFilesClosed(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	before := webMemfds(t)
	memfd := func() *os.File { return webMemfd(t, 4096, 1, 1, true) }
	for _, m := range []struct {
		msg   string
		files []*os.File
	}{
		{`not json`, []*os.File{memfd()}},
		{`{"t":"state","view":1,"url":"https://example.com/"}`, []*os.File{memfd(), memfd()}},
		{`{"t":"frame","view":7}`, []*os.File{memfd()}},
		{`{"t":"frame","view":1,"seq":3}`, []*os.File{memfd()}},
	} {
		if err := webSend(r.web, []byte(m.msg), m.files...); err != nil {
			t.Fatal(err)
		}
	}
	r.sync(t)
	if n := webMemfds(t) - before; n != 0 {
		t.Fatalf("%d of the 5 descriptors the web process sent are open in the Shell", n)
	}
}

// A surface is kept only if its size is sealed and its header is the
// view's: the renderer, and the Shell for a renderer without shared
// memory, map it, and one the web process shrank under the mapping
// crashed them. The Shell kept any memfd of any header.
func TestWebSurfaceSealed(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	w, h := r.wv.w, r.wv.h
	size := webSurfaceBytes(w, h)
	surface := []byte(fmt.Sprintf(`{"t":"surface","view":1,"w":%d,"h":%d}`, w, h))
	for name, f := range map[string]*os.File{
		"unsealed":       webMemfd(t, size, uint32(w), uint32(h), false),
		"another header": webMemfd(t, size, 1<<32-1, 1<<32-1, true),
		"too short":      webMemfd(t, webSurfaceBytes(1, 1), uint32(w), uint32(h), true),
	} {
		if err := webSend(r.web, surface, f); err != nil {
			t.Fatal(err)
		}
		r.sync(t)
		var kept bool
		_ = c.onLoop(func() error { kept = r.wv.file != nil; return nil })
		if kept {
			t.Fatalf("%s: the Shell kept the surface", name)
		}
	}
	if err := webSend(r.web, surface, webMemfd(t, size, uint32(w), uint32(h), true)); err != nil {
		t.Fatal(err)
	}
	r.sync(t)
	_ = c.onLoop(func() error {
		if r.wv.file == nil || media.SealedSurface(r.wv.file, w, h) != nil {
			t.Errorf("phone-webview's kind of surface was not kept")
		}
		return nil
	})
}

// When the web process ends on its own (a crash, its memory limit), the
// Shell closes its end of the control socket too: it stayed open.
func TestWebProcEndedClosesControl(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	r.end(t)
	if _, err := r.p.ctl.Write([]byte(`{"t":"close","view":1}`)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("writing to the ended web process: %v, want its socket closed", err)
	}
}

// webPlant is what a web process leaves in its data directory for the
// Shell: the Shell's secret behind a link, a FIFO, the uploads folder a
// link out of it.
type webPlant struct {
	data, secret, outside string
}

func plantWebData(t *testing.T, c *Core, a *App) webPlant {
	t.Helper()
	p := webPlant{data: c.webData(a), secret: filepath.Join(t.TempDir(), "secret"), outside: t.TempDir()}
	if err := os.WriteFile(p.secret, []byte("the Shell's secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	dl := filepath.Join(p.data, "downloads")
	if err := os.MkdirAll(dl, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dl, "page.txt"), []byte("from the page"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.secret, filepath.Join(dl, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dl, "fifo.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Whatever opened the FIFO waiting is let go when the test ends.
	t.Cleanup(func() {
		if f, err := os.OpenFile(filepath.Join(dl, "fifo.txt"), os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})
	if err := os.Symlink(p.outside, filepath.Join(p.data, "uploads")); err != nil {
		t.Fatal(err)
	}
	return p
}

// onLoopIn is onLoop that fails rather than waits for ever.
func onLoopIn(t *testing.T, c *Core, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	c.Post(func() { f(); close(done) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s held the Shell's loop for 5 s", what)
	}
}

// A download is taken only from the web process's downloads folder and
// only if it is a file: a link the web process left there brought the
// file it points to into Files (any the Shell can read, granted to the
// page), and a FIFO held the Shell's loop until someone wrote to it.
func TestWebDownloadStaysInside(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	plantWebData(t, c, r.a)
	download := func(name string) {
		t.Helper()
		onLoopIn(t, c, "downloading "+name, func() { c.webDownload(r.wv, webMsg{T: "download", Name: name, OK: true}) })
	}
	download("link.txt")
	download("page.txt")
	onLoopIn(t, c, "the files", func() {
		var names []string
		for _, f := range c.files.Items {
			raw, _ := os.ReadFile(c.files.path(f))
			if strings.Contains(string(raw), "secret") {
				t.Errorf("Files took %s, the Shell's secret", f.Name)
			}
			names = append(names, f.Name)
		}
		if len(names) != 1 || names[0] != "page.txt" {
			t.Errorf("Files has %q, want the page's download", names)
		}
	})
	download("fifo.txt")
}

// A download's notices are the host app's own notifications: an installed
// app whose notifications the user switched off, or that never declared
// them, gets none, and its failed download is said in a toast (before,
// both kinds stayed in the centre with a banner). The system's apps, the
// browser among them, declare no notifications and post them as before.
func TestDownloadNoticesFollowTheAppsNotifications(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	dl := filepath.Join(c.webData(r.a), "downloads")
	if err := os.MkdirAll(dl, 0o700); err != nil {
		t.Fatal(err)
	}
	download := func(name string, ok bool) (notices int, banner, inFiles bool, toast string) {
		t.Helper()
		if ok {
			if err := os.WriteFile(filepath.Join(dl, name), []byte("from the page"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		onLoopIn(t, c, "downloading "+name, func() {
			c.fg, c.notifs, c.banner, c.toast, r.a.alerts = nil, nil, nil, nil, nil
			c.webDownload(r.wv, webMsg{T: "download", Name: name, OK: ok})
			for _, x := range c.notifs {
				if x.app == r.a {
					notices++
				}
			}
			banner = c.bannerUp() != nil
			for _, f := range c.files.Items {
				inFiles = inFiles || f.Name == name
			}
			if c.toast != nil {
				toast = c.toast.body
			}
		})
		return notices, banner, inFiles, toast
	}
	for i, tc := range []struct {
		what      string
		installed bool
		perms     []string
		state     string
		posted    bool
	}{
		{"an installed app whose notifications the user switched off", true, []string{ui.PermNotify}, "denied", false},
		{"an installed app without the notifications permission", true, nil, "", false},
		{"an installed app with its notifications on", true, []string{ui.PermNotify}, "granted", true},
		{"a system app declaring no notifications (the browser)", false, nil, "", true},
	} {
		onLoopIn(t, c, "the host app", func() {
			r.a.M.installed, r.a.M.Permissions = tc.installed, tc.perms
			c.broker.perms[r.a.M.ID] = map[string]string{ui.PermNotify: tc.state}
		})
		want := 0
		if tc.posted {
			want = 1
		}
		name := fmt.Sprintf("page%d.txt", i)
		n, banner, inFiles, toast := download(name, true)
		if n != want || banner != tc.posted {
			t.Errorf("%s: a finished download left %d notices (banner %v), want %d (banner %v)", tc.what, n, banner, want, tc.posted)
		}
		if !inFiles || toast != tr.T("Downloaded to Files: %s", name) {
			t.Errorf("%s: a finished download: in Files %v, toast %q", tc.what, inFiles, toast)
		}
		name = fmt.Sprintf("gone%d.bin", i)
		n, banner, _, toast = download(name, false)
		if n != want || banner != tc.posted {
			t.Errorf("%s: a failed download left %d notices (banner %v), want %d (banner %v)", tc.what, n, banner, want, tc.posted)
		}
		if wantToast := tr.T("%s: %s", tr.T("Download failed"), name); !tc.posted && toast != wantToast {
			t.Errorf("%s: a failed download's toast is %q, want %q", tc.what, toast, wantToast)
		}
	}
}

// A file picked for a page is written only into the web process's
// uploads folder: the folder made a link out of it, or a link in it in
// the file's place, made the Shell write wherever they pointed.
func TestWebUploadStaysInside(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	p := plantWebData(t, c, r.a)
	onLoopIn(t, c, "a download", func() { c.webDownload(r.wv, webMsg{T: "download", Name: "page.txt", OK: true}) })
	pick := func() {
		t.Helper()
		var err error
		onLoopIn(t, c, "choosing a file", func() {
			c.webChooseFile(r.wv, webMsg{T: "choose-file", View: 1, ID: 1})
			m, ok := c.overlays[len(c.overlays)-1].(*menuOverlay)
			if !ok || len(m.entries) != 1 {
				err = fmt.Errorf("no menu of the one file: %+v", c.overlays)
				return
			}
			c.popOverlay(m)
			m.entries[0].run()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	pick()
	if ents, _ := os.ReadDir(p.outside); len(ents) != 0 {
		t.Errorf("the pick was written through the uploads link: %v", ents)
	}
	if err := os.Remove(filepath.Join(p.data, "uploads")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p.data, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.secret, filepath.Join(p.data, "uploads", "page.txt")); err != nil {
		t.Fatal(err)
	}
	pick()
	if raw, _ := os.ReadFile(p.secret); string(raw) != "the Shell's secret" {
		t.Errorf("the pick was written through a link in the uploads folder: the secret is now %q", raw)
	}
}

// The content blocker's rules go into the web data directory only: a
// link left in their place made the Shell write them wherever it pointed.
func TestWebBlockRulesStayInside(t *testing.T) {
	c := loopCore(t, t.TempDir())
	r := newWebRig(t, c)
	p := plantWebData(t, c, r.a)
	system := filepath.Join(filepath.Dir(c.cfg.AppsDir), "web")
	if err := os.MkdirAll(system, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(system, "blocklist.json"), []byte(`[]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.secret, filepath.Join(p.data, "blocklist.json")); err != nil {
		t.Fatal(err)
	}
	onLoopIn(t, c, "the blocker's rules", func() {
		r.a.M.Settings = []ui.AppSetting{{Key: "content_blocking", Type: "toggle", Default: true}}
		if _, ok := c.webBlockRules(r.a); ok {
			t.Errorf("the rules were written in place of a link")
		}
	})
	if raw, _ := os.ReadFile(p.secret); string(raw) != "the Shell's secret" {
		t.Errorf("the rules were written through the link: the secret is now %q", raw)
	}
}
