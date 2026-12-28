package shell

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/datacrypt/datacrypttest"
	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/statefile/statefiletest"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// credTestDirs are the Shell's directories of the credential class
// (datacrypt/classes.txt).
var credTestDirs = []string{"apps", "web", "media", "files", "backups", "jscache", "store"}

// credRig is a Shell started on a state with the user's data in the
// credential class, encrypted as given (statefile.Plain: a board without
// crypt), phone-keystored and phone-smsd faked, and what the test's own
// process does in the class watched (treeWatch). phone-keystored attests
// for the store with keys, where set.
type credRig struct {
	t                *testing.T
	c                *Core
	log              *syncBuffer
	apps, state, run string
	// persist and kern are the Shell's PersistDir and DataKernel, none
	// unless set before start.
	persist string
	kern    datacrypt.Kernel
	// jsOld is the temporary file of an app's bytecode a killed writer left.
	jsOld string
	watch *treeWatch
	ks    atomic.Pointer[keystore.LockStatus]
	keys  atomic.Pointer[keystore.Store]
	mu    sync.Mutex
	parts []string // the messages whose part phone-smsd handed over
	moved []string // and those it heard went into the library
}

func newCredRig(t *testing.T, crypt statefile.Crypt) *credRig {
	t.Helper()
	r := buildCredRig(t, crypt)
	r.start()
	return r
}

// buildCredRig is newCredRig without the start.
func buildCredRig(t *testing.T, crypt statefile.Crypt) *credRig {
	t.Helper()
	root := t.TempDir()
	r := &credRig{t: t, log: &syncBuffer{}, apps: filepath.Join(root, "apps"), state: filepath.Join(root, "state"), run: filepath.Join(root, "run")}
	for _, id := range []string{"com.test.a", appDialer, healthApp, appMessages} {
		r.write(filepath.Join(r.apps, id, "manifest.json"), `{"id": "`+id+`", "name": "`+id+`", "exec": "true"}`)
	}
	if err := os.MkdirAll(r.run, 0o700); err != nil {
		t.Fatal(err)
	}
	lib := openMedia(filepath.Join(r.state, "media"), "", t.Logf)
	for _, it := range slices.Clone(lib.items) {
		lib.remove(it)
	}
	if _, err := lib.add(picturePNG(12, 8), "kept", time.Now()); err != nil {
		t.Fatal(err)
	}
	addedThumbsMade(t, lib)
	if _, err := openFiles(filepath.Join(r.state, "files"), t.Logf).add("kept.txt", []byte("kept"), time.Now()); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(r.state, "apps", "com.test.a", "kept.json"), "{}")
	r.write(filepath.Join(r.state, "web", "com.test.a", "Cookies"), "kept")
	r.write(filepath.Join(r.state, "backups", "kept.kbak"), "kept")
	r.write(filepath.Join(r.state, "store", "licences.json"), `{"push_seq": 1}`)
	r.write(filepath.Join(r.state, "packages", "com.test.gone.gone-1", "manifest.json"), `{"id": "com.test.gone", "name": "gone", "exec": "true"}`)
	r.write(filepath.Join(r.state, "apps", "com.test.gone", "kept.json"), "{}")
	r.jsOld = filepath.Join(r.state, "jscache", "com.test.a", jsCacheFile+".new")
	statefiletest.LeaveOld(t, r.jsOld, []byte("cut short"))
	r.write(filepath.Join(r.state, "shell", "jobs.json"), fmt.Sprintf(`{"jobs": [{"app": "com.test.a", "id": "sync", "every_min": 15, "next": %q}]}`,
		time.Now().Add(-time.Hour).Format(time.RFC3339)))
	if crypt != statefile.Plain {
		r.encrypt(crypt)
	}
	r.ks.Store(&keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}, CredentialLocked: crypt == statefile.Locked})
	if _, err := wire.ServeHub(filepath.Join(r.run, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		switch method {
		case keystore.MethodLockStatus:
			return *r.ks.Load(), nil
		case keystore.MethodPayStatus:
			return keystore.PayStatus{}, nil
		case svc.KeyAttest:
			if ks := r.keys.Load(); ks != nil {
				var p struct{ App, Nonce, Alg string }
				_ = json.Unmarshal(params, &p)
				return ks.Attest(p.App, p.Nonce, p.Alg)
			}
		}
		return nil, errors.New("unexpected " + method)
	}); err != nil {
		t.Fatal(err)
	}
	picture := picturePNG(16, 16)
	if _, err := wire.ServeHub(filepath.Join(r.run, svc.SmsdSock), func(method string, params json.RawMessage) (any, error) {
		var a svc.SMSPartArgs
		_ = json.Unmarshal(params, &a)
		r.mu.Lock()
		defer r.mu.Unlock()
		switch method {
		case svc.SMSPart:
			r.parts = append(r.parts, a.ID)
			return svc.SMSPartRes{Type: "image/png", Data: picture}, nil
		case svc.SMSPartMedia:
			r.moved = append(r.moved, a.ID)
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	var roots []string
	for _, d := range credTestDirs {
		roots = append(roots, filepath.Join(r.state, d))
	}
	r.watch = watchTrees(t, roots...)
	return r
}

// start starts the rig's Shell on its state, as a boot does, or a restart
// of phone-display.service.
func (r *credRig) start() {
	r.t.Helper()
	c, err := New(Config{W: 40, H: 24, AppsDir: r.apps, RunDir: r.run, StateDir: r.state, PersistDir: r.persist, DataKernel: r.kern, Log: r.log})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(c.Shutdown)
	jobsWritten(r.t, c)
	c.booted = time.Now().Add(-bootDuration)
	c.powerOverride = &Power{Level: 82}
	r.c = c
	r.pump("phone-keystored's first answer", func() bool { return c.lock.heard })
}

// restart stops the rig's Shell and starts another on the same state.
func (r *credRig) restart() {
	r.t.Helper()
	r.c.Shutdown()
	r.start()
}

// offLoop runs f off the loop, as a session's goroutine does (a computer's
// copy, a Bluetooth device's offer, the developer link), and what is
// posted to the loop meanwhile.
func (r *credRig) offLoop(what string, f func()) {
	r.t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	end := time.After(raceScale * 30 * time.Second)
	for {
		select {
		case <-done:
			return
		case g := <-r.c.ev:
			g()
		case <-end:
			r.t.Fatalf("still waiting for %s; the Shell's log:\n%s", what, r.log.String())
		}
	}
}

func (r *credRig) write(path, data string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// encrypt has the class's directories encrypted, open or locked.
func (r *credRig) encrypt(crypt statefile.Crypt) {
	dirs := map[string]statefile.Crypt{}
	for _, d := range credTestDirs {
		dirs[filepath.Join(r.state, d)] = crypt
	}
	statefiletest.Encrypt(r.t, dirs)
}

// pump runs what is posted to the loop until done.
func (r *credRig) pump(what string, done func() bool) {
	r.t.Helper()
	end := time.After(raceScale * 30 * time.Second)
	for !done() {
		select {
		case f := <-r.c.ev:
			f()
		case <-end:
			r.t.Fatalf("still waiting for %s; the Shell's log:\n%s", what, r.log.String())
		}
	}
}

// settle runs what is posted to the loop for d.
func (r *credRig) settle(d time.Duration) {
	end := time.After(d)
	for {
		select {
		case f := <-r.c.ev:
			f()
		case <-end:
			return
		}
	}
}

// lockStatus has phone-keystored answer st and the Shell ask it, as the
// lock screen does after a PIN.
func (r *credRig) lockStatus(st keystore.LockStatus) {
	r.t.Helper()
	r.ks.Store(&st)
	heard := false
	r.c.lockRefresh(func() { heard = true })
	r.pump("phone-keystored's answer", func() bool { return heard })
}

// goneCode is the code of an app whose uninstall a power cut stopped,
// its data still in apps/.
func (r *credRig) goneCode() string {
	return filepath.Join(r.state, "packages", "com.test.gone.gone-1")
}

// uninstallFinished fails r's test unless that uninstall is done.
func (r *credRig) uninstallFinished() {
	r.t.Helper()
	for _, p := range []string{filepath.Join(r.state, "apps", "com.test.gone"), r.goneCode()} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			r.t.Errorf("%s, of an uninstall a power cut stopped, still there: %v", p, err)
		}
	}
}

func (r *credRig) smsdHeard() (parts, moved int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.parts), len(r.moved)
}

// credSMS is a multimedia message with a picture phone-smsd keeps.
func credSMS() ui.SMS {
	return ui.SMS{ID: "s1", Thread: "t1", Dir: "in", Peer: "+8613800138000", Text: "a picture", At: time.Now().Unix(),
		Parts: []ui.SMSPart{{Type: "image/png", Local: true}}}
}

// treeWatch tells what the test's process does in directories: opened,
// made, written, removed, renamed or changed in mode. Other processes'
// events are only logged, as another process on the machine (a virus
// scanner reading new files) may open what the rig wrote; the Shell's
// children are not seen either. fanotify tells them apart, as an
// unprivileged listener reads every other process's pid as 0; where it is
// refused (before Linux 5.13, or a file system without file handles)
// inotify sees every process's. The events' bits are the same in both.
type treeWatch struct {
	fd      int
	fan     bool
	dirs    map[int32]string  // inotify's watch descriptors
	handles map[string]string // fanotify's directory handles
}

const treeWatchEvents = unix.IN_OPEN | unix.IN_CREATE | unix.IN_DELETE | unix.IN_MODIFY | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_ATTRIB

func watchTrees(t *testing.T, roots ...string) *treeWatch {
	t.Helper()
	var dirs []string
	for _, root := range roots {
		if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				dirs = append(dirs, p)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	w := &treeWatch{dirs: map[int32]string{}, handles: map[string]string{}}
	err := w.fanotify(dirs)
	if err == nil {
		t.Cleanup(func() { unix.Close(w.fd) })
		return w
	}
	t.Logf("fanotify: %v: inotify sees every process's events", err)
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatalf("inotify: %v", err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	w.fd = fd
	for _, d := range dirs {
		wd, err := unix.InotifyAddWatch(fd, d, treeWatchEvents)
		if err != nil {
			t.Fatal(err)
		}
		w.dirs[int32(wd)] = d
	}
	return w
}

func (w *treeWatch) fanotify(dirs []string) error {
	fd, err := unix.FanotifyInit(unix.FAN_CLASS_NOTIF|unix.FAN_REPORT_DFID_NAME|unix.FAN_CLOEXEC|unix.FAN_NONBLOCK, unix.O_RDONLY)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if err := unix.FanotifyMark(fd, unix.FAN_MARK_ADD, treeWatchEvents|unix.FAN_EVENT_ON_CHILD|unix.FAN_ONDIR, unix.AT_FDCWD, d); err != nil {
			unix.Close(fd)
			return fmt.Errorf("%s: %w", d, err)
		}
	}
	for _, d := range append(dirs, filepath.Dir(dirs[0])) {
		h, _, err := unix.NameToHandleAt(unix.AT_FDCWD, d, 0)
		if err != nil {
			unix.Close(fd)
			return fmt.Errorf("the handle of %s: %w", d, err)
		}
		w.handles[fmt.Sprintf("%d:%x", h.Type(), h.Bytes())] = d
	}
	w.fd, w.fan = fd, true
	return nil
}

// take is what was done since the last take, a path and its event each.
func (w *treeWatch) take(t *testing.T) []string {
	t.Helper()
	var out []string
	buf := make([]byte, 64<<10)
	for {
		n, err := unix.Read(w.fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if w.fan {
			out = append(out, w.fanEvents(t, buf[:n])...)
			continue
		}
		for b := buf[:n]; len(b) >= unix.SizeofInotifyEvent; {
			l := int(binary.NativeEndian.Uint32(b[12:]))
			name := strings.TrimRight(string(b[unix.SizeofInotifyEvent:unix.SizeofInotifyEvent+l]), "\x00")
			dir := w.dirs[int32(binary.NativeEndian.Uint32(b))]
			out = append(out, fmt.Sprintf("%s: event %#x", filepath.Join(dir, name), binary.NativeEndian.Uint32(b[4:])))
			b = b[unix.SizeofInotifyEvent+l:]
		}
	}
}

// fanEvents are the events in b (struct fanotify_event_metadata, each
// followed by a directory's handle and a name) that this process caused.
func (w *treeWatch) fanEvents(t *testing.T, b []byte) []string {
	t.Helper()
	var out []string
	for len(b) >= 24 {
		size, meta := int(binary.NativeEndian.Uint32(b)), int(binary.NativeEndian.Uint16(b[6:]))
		if size < meta || size > len(b) {
			t.Fatalf("fanotify: an event of %d bytes, %d of them its header, in %d", size, meta, len(b))
		}
		mask, pid := binary.NativeEndian.Uint64(b[8:]), int(int32(binary.NativeEndian.Uint32(b[20:])))
		path := "?"
		for info := b[meta:size]; len(info) >= 20; {
			l, kind := int(binary.NativeEndian.Uint16(info[2:])), info[0]
			hlen := int(binary.NativeEndian.Uint32(info[12:]))
			if l < 20+hlen || l > len(info) {
				t.Fatalf("fanotify: an information record of %d bytes, its handle %d", l, hlen)
			}
			if kind == unix.FAN_EVENT_INFO_TYPE_DFID_NAME || kind == unix.FAN_EVENT_INFO_TYPE_DFID {
				dir, ok := w.handles[fmt.Sprintf("%d:%x", int32(binary.NativeEndian.Uint32(info[16:])), info[20:20+hlen])]
				if !ok {
					dir = "(a directory not watched)"
				}
				path = filepath.Join(dir, strings.TrimRight(string(info[20+hlen:l]), "\x00"))
			}
			info = info[l:]
		}
		if ev := fmt.Sprintf("%s: event %#x", path, mask); pid == os.Getpid() {
			out = append(out, ev)
		} else {
			t.Logf("another process's (pid %d), not counted: %s", pid, ev)
		}
		b = b[size:]
	}
	return out
}

// The credential class's watch counts what the test's process does, not
// what another process does there. Before, cat's open below was counted,
// and TestNothingOfTheCredentialClassOpensBeforeTheFirstUnlock failed now
// and then on the cloud build host with opens of every file the rig wrote.
func TestTreeWatchCountsThisProcessOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "apps")
	f := filepath.Join(dir, "com.test.a", "kept.json")
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := watchTrees(t, dir)
	if !w.fan {
		t.Skip("no fanotify: inotify sees every process's opens")
	}
	if out, err := exec.Command("cat", f).CombinedOutput(); err != nil || string(out) != "{}" {
		t.Fatalf("cat: %q, %v", out, err)
	}
	if got := w.take(t); len(got) != 0 {
		t.Errorf("another process's open counted: %q", got)
	}
	if _, err := os.ReadFile(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := w.take(t)
	for _, want := range []struct {
		path string
		ev   uint64
	}{{f, unix.IN_OPEN}, {filepath.Join(dir, "new.json"), unix.IN_CREATE}} {
		if !slices.ContainsFunc(got, func(g string) bool {
			var ev uint64
			_, err := fmt.Sscanf(g, want.path+": event %v", &ev)
			return err == nil && ev&want.ev != 0
		}) {
			t.Errorf("this process's events %q, want %s's %#x among them", got, want.path, want.ev)
		}
	}
}

// On a board whose data is encrypted the Shell starts before the first
// right lock-screen PIN, with the credential class locked: it opens
// nothing there. The media library and Files are empty, an app does not
// open (the dialer does, its data under the run directory), a push and a
// job for an app wait, a text still comes in and is shown, its picture
// stays with phone-smsd. Once phone-keystored says the class is open the
// library and Files are there, the picture goes in, the push starts the
// app, the job runs and the bytecode cache's leftover goes. Before, the
// Shell read the media library at the start (an empty one, which it
// would then have written over the user's) and started apps whose data
// directory was not there to use.
func TestNothingOfTheCredentialClassOpensBeforeTheFirstUnlock(t *testing.T) {
	r := newCredRig(t, statefile.Locked)
	c := r.c
	a, dialer := c.appByID("com.test.a"), c.appByID(appDialer)
	if n, m := len(c.media.items), len(c.files.Items); n != 0 || m != 0 {
		t.Errorf("before the first unlock the media library has %d items, Files %d", n, m)
	}
	c.Launch(a, "")
	if want := tr.T("Cannot start: %v", tr.T("Your data is still locked")); a.running || c.toast == nil || c.toast.body != want {
		t.Errorf("an app opened before the first unlock: running %v, toast %+v, want %q", a.running, c.toast, want)
	}
	c.pushMsg(push.Message{ID: "p1", App: a.M.ID, Data: "for the app"})
	if a.running || len(a.pushQ) != 1 {
		t.Errorf("a push before the first unlock: the app running %v, %d pushes held", a.running, len(a.pushQ))
	}
	c.runJobs()
	if runs, _ := c.JobRuns(a.M.ID, "sync"); runs != 0 || c.JobHeld(a.M.ID, "sync") != "its data is locked until the first unlock" {
		t.Errorf("a job before the first unlock: ran %d times, waits for %q", runs, c.JobHeld(a.M.ID, "sync"))
	}
	c.Launch(dialer, "")
	if !dialer.running {
		t.Fatalf("the dialer did not start before the first unlock; the Shell's log:\n%s", r.log.String())
	}
	if _, err := os.Stat(filepath.Join(r.run, "apps-before-unlock", appDialer)); err != nil {
		t.Errorf("the dialer's data directory before the first unlock: %v", err)
	}
	c.smsMessage(credSMS(), true)
	if !slices.ContainsFunc(c.notifs, func(n *notif) bool { return n.n.ID == "sms:t1" }) {
		t.Error("a text that came before the first unlock was not shown")
	}
	r.settle(300 * time.Millisecond)
	if parts, _ := r.smsdHeard(); parts != 0 || len(c.media.items) != 0 {
		t.Errorf("before the first unlock phone-smsd handed over %d pictures, the library has %d", parts, len(c.media.items))
	}
	if got := r.watch.take(t); len(got) != 0 {
		t.Errorf("before the first unlock the Shell opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
	}
	if _, err := os.Stat(r.goneCode()); err != nil {
		t.Errorf("before the first unlock an uninstall cut short lost its code, its data still there: %v", err)
	}

	r.encrypt(statefile.Open)
	c.unlockNow("PIN")
	r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}})
	r.pump("the library with the message's picture", func() bool { return len(c.media.items) == 2 })
	r.pump("phone-smsd hearing the picture went into the library", func() bool { _, moved := r.smsdHeard(); return moved == 1 })
	if len(c.files.Items) != 1 {
		t.Errorf("after the first unlock Files has %d items", len(c.files.Items))
	}
	if !strings.Contains(r.log.String(), "what waited for the first unlock: started com.test.a in the background") {
		t.Errorf("the push held until the first unlock did not start the app; the Shell's log:\n%s", r.log.String())
	}
	if runs, _ := c.JobRuns(a.M.ID, "sync"); runs != 1 {
		t.Errorf("the job held until the first unlock ran %d times", runs)
	}
	statefiletest.Gone(t, r.jsOld)
	r.uninstallFinished()
	c.Launch(a, "")
	if !a.running {
		t.Errorf("an app does not open after the first unlock; the Shell's log:\n%s", r.log.String())
	}
}

// A start with the credential class open, on a board without encryption
// or after the first unlock (the Shell restarted), is as it always was:
// the library and Files open at the start, a push starts its app at once,
// the job runs, apps keep their data under apps/, a message's picture
// goes into the library.
func TestAStartWithTheCredentialClassOpenIsAsBefore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		crypt statefile.Crypt
	}{{"without encryption", statefile.Plain}, {"encrypted and open", statefile.Open}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCredRig(t, tc.crypt)
			c := r.c
			a := c.appByID("com.test.a")
			if n, m := len(c.media.items), len(c.files.Items); n != 1 || m != 1 {
				t.Errorf("at the start the media library has %d items, Files %d", n, m)
			}
			statefiletest.Gone(t, r.jsOld)
			r.uninstallFinished()
			c.pushMsg(push.Message{ID: "p1", App: a.M.ID, Data: "for the app"})
			if !a.running {
				t.Fatalf("a push did not start its app; the Shell's log:\n%s", r.log.String())
			}
			if runs, _ := c.JobRuns(a.M.ID, "sync"); runs != 1 {
				t.Errorf("the due job ran %d times", runs)
			}
			c.Launch(c.appByID(appDialer), "")
			if _, err := os.Stat(filepath.Join(r.state, "apps", appDialer)); err != nil {
				t.Errorf("the dialer's data directory: %v", err)
			}
			if _, err := os.Stat(filepath.Join(r.run, "apps-before-unlock")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("an app's data under the run directory: %v", err)
			}
			c.smsMessage(credSMS(), true)
			r.pump("the library with the message's picture", func() bool { return len(c.media.items) == 2 })
			if slices.ContainsFunc(c.notifs, func(n *notif) bool { return n.n.ID == "credential-locked" }) {
				t.Error("the class open, the Shell says it is locked")
			}
		})
	}
}

// A right PIN that phone-keystored could not open the credential class
// with (lock.status's credential_err) unlocks the phone, and the Shell
// says in a notification that apps, photos and files did not open; an
// app refused says why. The PIN again opening the class takes the
// notification away and opens all. Before, only the Shell's log said it.
func TestARightPINThatDidNotOpenTheCredentialClassIsSaid(t *testing.T) {
	r := newCredRig(t, statefile.Locked)
	c := r.c
	shown := func() *notif {
		for _, n := range c.notifs {
			if n.app == c.sys && n.n.ID == "credential-locked" {
				return n
			}
		}
		return nil
	}
	c.unlockNow("PIN")
	r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}, CredentialLocked: true, CredentialErr: "adding the key: no such device"})
	if n := shown(); n == nil || n.n.Title != tr.T("Your data is still locked") ||
		n.n.Body != tr.T("The PIN was right, but apps, photos and files did not open. Lock the phone and enter the PIN again.") {
		t.Fatalf("no notification that the class did not open: %+v", n)
	}
	c.Launch(c.appByID("com.test.a"), "")
	if want := tr.T("Cannot start: %v", tr.T("Your data is still locked")); c.toast == nil || c.toast.body != want {
		t.Errorf("an app refused: toast %+v, want %q", c.toast, want)
	}
	r.encrypt(statefile.Open)
	r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}})
	if n := shown(); n != nil || len(c.media.items) != 1 {
		t.Errorf("the class open: the notification %+v, the library %d items", n, len(c.media.items))
	}
}

// unlock has the class open and phone-keystored say so, as the first
// right PIN does.
func (r *credRig) unlock() {
	r.t.Helper()
	r.encrypt(statefile.Open)
	r.c.unlockNow("PIN")
	r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}})
}

// The pictures of a multimedia message that came before the first unlock
// wait on a list in shell/ (the device class), with what names and
// fetches them and not the text: a Shell restarted before the unlock
// takes them into the library after it, and the list goes once they are
// in. Before, the list was in the Shell's memory only: the restarted
// Shell never took them, and they stayed with phone-smsd.
func TestHeldPicturesOutliveARestartBeforeTheFirstUnlock(t *testing.T) {
	r := newCredRig(t, statefile.Locked)
	r.c.smsMessage(credSMS(), true)
	r.restart()
	held := filepath.Join(r.state, "shell", "mms-held.json")
	raw, err := os.ReadFile(held)
	if err != nil {
		t.Errorf("the pictures waiting for the first unlock are not listed in shell/: %v", err)
	}
	if strings.Contains(string(raw), credSMS().Text) {
		t.Errorf("the list keeps the message's text: %s", raw)
	}
	r.settle(300 * time.Millisecond)
	if parts, _ := r.smsdHeard(); parts != 0 || len(r.c.media.items) != 0 {
		t.Errorf("before the first unlock phone-smsd handed over %d pictures, the library has %d", parts, len(r.c.media.items))
	}
	if got := r.watch.take(t); len(got) != 0 {
		t.Errorf("before the first unlock a Shell opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
	}

	r.unlock()
	r.pump("the library with the picture held across the restart", func() bool { return len(r.c.media.items) == 2 })
	r.pump("phone-smsd hearing the picture went into the library", func() bool { _, moved := r.smsdHeard(); return moved == 1 })
	if _, err := os.Stat(held); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the list is still there once its pictures are in the library: %v", err)
	}
}

// Before the first unlock a file a computer copies in over the cable,
// into Backups or any other folder, and one a Bluetooth device offers are
// refused before anything of them is read, and the phone says why
// ("Unlock the phone to receive files"); so does the computer's answer,
// and the device is refused without the user being asked. Once the class
// is open files come in again. Before, a backup coming in was written
// into the locked backups/ (only the kernel refused it), a file over
// Bluetooth was offered to the user and then failed in the locked Files,
// and the phone said nothing.
func TestFilesComingInBeforeTheFirstUnlockAreRefused(t *testing.T) {
	r := newCredRig(t, statefile.Locked)
	c := r.c
	why := tr.T("Unlock the phone to receive files")
	lib := usbLibrary{c}
	for _, f := range []struct{ folder, name string }{
		{"backups", "from-pc.kbak"}, {"photos", "Beach.png"}, {"videos", "Holiday.webm"}, {"music", "Album/01.flac"}, {"files", "notes.txt"},
	} {
		c.toast = nil
		body := strings.NewReader("from the computer")
		var got string
		var err error
		r.offLoop("the copy's answer", func() { got, err = lib.Save(f.folder, f.name, body) })
		if err == nil || err.Error() != why || body.Len() != len("from the computer") {
			t.Errorf("%s before the first unlock: kept %q, answered %v, %d bytes read; want the answer %q, none read",
				f.folder, got, err, len("from the computer")-body.Len(), why)
		}
		if c.toast == nil || c.toast.body != why {
			t.Errorf("%s before the first unlock: the phone shows %+v, want %q", f.folder, c.toast, why)
		}
	}
	c.toast = nil
	in := &btInbox{c: c, from: "Car kit"}
	var took bool
	r.offLoop("the Bluetooth offer's answer", func() { took = in.Offer("notes.txt", "text/plain", 5) })
	if asked := slices.ContainsFunc(c.overlays, func(o overlay) bool { _, ok := o.(*confirmOverlay); return ok }); took || asked {
		t.Errorf("a file over Bluetooth before the first unlock: taken %v, the user asked %v", took, asked)
	}
	if c.toast == nil || c.toast.body != why {
		t.Errorf("a file over Bluetooth before the first unlock: the phone shows %+v, want %q", c.toast, why)
	}
	if got := r.watch.take(t); len(got) != 0 {
		t.Errorf("before the first unlock a file coming in opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
	}

	r.unlock()
	var got string
	var err error
	r.offLoop("the copy's answer", func() { got, err = lib.Save("files", "notes.txt", strings.NewReader("from the computer")) })
	if err != nil || got != "notes.txt" {
		t.Errorf("a copy into Files after the first unlock: %q, %v", got, err)
	}
}

// Before the first unlock the phone is locked with its PIN, so the
// developer link refuses everything (TestDevLinkClosedBeforeTheFirstUnlock).
// Unlocked with the class still locked (the PIN was right, the class did
// not open), it installs nothing (the app would not start, its bytecode
// cache could not be written), nor uninstalls an app or pushes into its
// data: phone-dev prints why, "unlock the phone first". Once the class is
// open the install goes through. Before, the install was taken, and an
// uninstall answered that the app was not installed.
func TestTheDeveloperLinkWaitsForTheFirstUnlock(t *testing.T) {
	r := newCredRig(t, statefile.Locked)
	c := r.c
	c.settings.DeveloperMode, c.usb.trusted, c.usb.simOn = true, true, true
	app := map[string]string{
		"manifest.json": `{"id": "com.example.devtest", "name": "Dev test", "exec": "app", "version": "1.0"}`,
		"app":           "#!/bin/sh\nexec cat <&3 >/dev/null\n",
	}
	raw, key := devPackage(t, filepath.Join(t.TempDir(), "devstore"), app, "app")
	dev := func(req devctl.Request, body []byte) (out string, err error) {
		r.offLoop("the developer link's answer", func() { out, err = devCall(c, req, body) })
		return out, err
	}
	trust := devctl.Request{Op: devctl.OpTrust, Key: key}
	_, err := dev(trust, nil)
	wantRefused(t, "trusting the development store under the PIN lock", err, errDevKeyLocked)
	c.unlockNow("PIN")
	if out, err := dev(trust, nil); err != nil {
		t.Fatalf("trusting the development store: %q, %v", out, err)
	}
	install := devctl.Request{Op: devctl.OpInstall}
	const why = "unlock the phone first"
	_, err = dev(install, raw)
	wantRefused(t, "an install before the first unlock", err, why)
	if _, err := os.Stat(filepath.Join(c.packagesDir(), "com.example.devtest")); err == nil {
		t.Error("installed before the first unlock")
	}
	_, err = dev(devctl.Request{Op: devctl.OpUninstall, App: "com.example.devtest"}, nil)
	wantRefused(t, "an uninstall before the first unlock", err, why)
	_, err = dev(devctl.Request{Op: devctl.OpPush, Path: "com.example.devtest:notes.txt"}, []byte("notes"))
	wantRefused(t, "a push into an app's data before the first unlock", err, why)
	if got := r.watch.take(t); len(got) != 0 {
		t.Errorf("before the first unlock the developer link opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
	}

	r.unlock()
	if out, err := dev(install, raw); err != nil || !strings.Contains(out, "installed com.example.devtest 1.0") {
		t.Fatalf("an install after the first unlock: %q, %v", out, err)
	}
}

// pausingKernel is a fake kernel whose policy for a directory named at
// waits for resume: a move caught in the middle.
type pausingKernel struct {
	*datacrypttest.Kernel
	at             string
	paused, resume chan struct{}
	once           sync.Once
}

func (k *pausingKernel) SetPolicy(dir string, p datacrypt.Policy) error {
	if filepath.Base(dir) == k.at {
		k.once.Do(func() {
			close(k.paused)
			<-k.resume
		})
	}
	return k.Kernel.SetPolicy(dir, p)
}

// On a data partition made before its board encrypted the user data, with
// the credential class's key under the lock-screen PIN, the boot's move
// leaves the class's directories for the first unlock: the Shell opens
// nothing there before it, then moves them once phone-keystored says the
// class is open, a notification saying why apps, photos and files wait.
// While they move none of them is open: no app starts, the library and
// Files are empty, a push and a job wait. Then they open moved, with what
// they held, the data file system trimmed once and the move done. Before,
// the Shell opened them unencrypted at its start and nothing moved them.
func TestTheFirstUnlockMovesTheCredentialClass(t *testing.T) {
	const crypt = "iv_ino_lblk_64"
	r := buildCredRig(t, statefile.Plain)
	k := &pausingKernel{Kernel: datacrypttest.New(), at: "media.crypt-new", paused: make(chan struct{}), resume: make(chan struct{})}
	r.kern, r.persist = k, filepath.Join(filepath.Dir(r.state), "slots")
	var trims []string
	datacrypt.FakeBootID("b1")
	datacrypt.FakeRoom(func(string) (int64, error) { return 1 << 40, nil })
	datacrypt.FakeTrim(func(path string) (int64, error) { trims = append(trims, path); return 1 << 20, nil })
	t.Cleanup(func() {
		datacrypt.FakeBootID("")
		datacrypt.FakeRoom(nil)
		datacrypt.FakeTrim(nil)
	})
	keys := map[string]datacrypt.Key{}
	for _, class := range []string{datacrypt.DE, datacrypt.CE} {
		id, err := k.AddKey(r.state, []byte("the key of "+class))
		if err != nil {
			t.Fatal(err)
		}
		keys[class] = datacrypt.Key{ID: id}
		raw, _ := json.Marshal(keystore.DataKey{Blob: "d3JhcHBlZA==", ID: id, PIN: class == datacrypt.CE})
		r.write(filepath.Join(keystore.DataKeysDir(r.state), class+".json"), string(raw))
	}
	if err := k.RemoveKey(r.state, keys[datacrypt.CE].ID); err != nil {
		t.Fatal(err)
	}
	if err := datacrypt.RequestMove(r.persist); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(r.persist, "datacrypt", "allowed"), "boot=b1\n")
	m, err := datacrypt.Move(k, r.state, r.persist, datacrypt.Classes(), crypt, keys)
	if err != nil || len(m.Waiting) != len(credTestDirs) || m.Done {
		t.Fatalf("the boot's move: %+v %v, want the credential class waiting", m, err)
	}
	boot := datacrypt.ApplyWhileMoving(k, r.state, datacrypt.Classes(), crypt, keys)
	if boot.Held[shellUnit] != "" {
		t.Fatalf("the boot holds the Shell back: %+v", boot)
	}
	if err := datacrypt.Hold(r.run, boot.Held, boot.Unheld); err != nil {
		t.Fatal(err)
	}
	if err := datacrypt.SetAtUnlock(r.run, crypt); err != nil {
		t.Fatal(err)
	}
	r.watch.take(t)
	r.ks.Store(&keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}, CredentialLocked: true})
	r.start()
	c := r.c
	a := c.appByID("com.test.a")
	refused := func(when string) {
		t.Helper()
		c.toast = nil
		c.Launch(a, "")
		if want := tr.T("Cannot start: %v", tr.T("Your data is still locked")); a.running || c.toast == nil || c.toast.body != want {
			t.Errorf("%s: an app opened: running %v, toast %+v", when, a.running, c.toast)
		}
		if n, m := len(c.media.items), len(c.files.Items); n != 0 || m != 0 {
			t.Errorf("%s: the media library has %d items, Files %d", when, n, m)
		}
	}
	moving := func() *notif {
		for _, n := range c.notifs {
			if n.app == c.sys && n.n.ID == "credential-moving" {
				return n
			}
		}
		return nil
	}
	refused("before the first unlock")
	if got := r.watch.take(t); len(got) != 0 {
		t.Errorf("before the first unlock the Shell opened or changed in the credential class:\n%s", strings.Join(got, "\n"))
	}

	if _, err := k.AddKey(r.state, []byte("the key of "+datacrypt.CE)); err != nil {
		t.Fatal(err)
	}
	c.unlockNow("PIN")
	r.lockStatus(keystore.LockStatus{PIN: true, Fingers: []keystore.Finger{}})
	select {
	case <-k.paused:
	case <-time.After(raceScale * 30 * time.Second):
		t.Fatalf("no move at the first unlock; the Shell's log:\n%s", r.log.String())
	}
	refused("while the class moves")
	if n := moving(); n == nil || n.n.Title != tr.T("Encrypting your data") || n.n.Body != tr.T("Apps, photos and files open once they are moved into encrypted folders.") {
		t.Errorf("while the class moves, the notification: %+v", n)
	}
	c.pushMsg(push.Message{ID: "p1", App: a.M.ID, Data: "for the app"})
	c.runJobs()
	if runs, _ := c.JobRuns(a.M.ID, "sync"); a.running || len(a.pushQ) != 1 || runs != 0 {
		t.Errorf("while the class moves: the app running %v, %d pushes held, the job ran %d times", a.running, len(a.pushQ), runs)
	}
	if v := c.dataCrypt(); v == nil || v.State != ui.DataCryptMoving || !slices.Contains(v.Left, "media") {
		t.Errorf("while the class moves, the page: %+v", v)
	}
	close(k.resume)
	r.pump("the class open after its move", func() bool { return !c.cred.locked })

	want, _ := datacrypt.PolicyFor(crypt, keys[datacrypt.CE].ID)
	for _, d := range credTestDirs {
		if got, err := k.Policy(filepath.Join(r.state, d)); err != nil || got != want {
			t.Errorf("%s: %v %v, want the credential class's policy", d, got, err)
		}
	}
	for path, data := range map[string]string{"apps/com.test.a/kept.json": "{}", "web/com.test.a/Cookies": "kept", "backups/kept.kbak": "kept",
		"store/licences.json": `{"push_seq": 1}`} {
		if got, err := os.ReadFile(filepath.Join(r.state, path)); err != nil || string(got) != data {
			t.Errorf("%s after the move: %q %v", path, got, err)
		}
	}
	if n, m := len(c.media.items), len(c.files.Items); n != 1 || m != 1 {
		t.Errorf("after the move the media library has %d items, Files %d", n, m)
	}
	if n := moving(); n != nil {
		t.Errorf("after the move, the notification: %+v", n)
	}
	if !strings.Contains(r.log.String(), "what waited for the first unlock: started com.test.a in the background") {
		t.Errorf("the push held while the class moved did not start the app; the Shell's log:\n%s", r.log.String())
	}
	if runs, _ := c.JobRuns(a.M.ID, "sync"); runs != 1 {
		t.Errorf("the job held while the class moved ran %d times", runs)
	}
	if !slices.Equal(trims, []string{r.state}) || !strings.Contains(r.log.String(), "credential: the data file system trimmed: 1024 KiB") {
		t.Errorf("trimmed %q; the Shell's log:\n%s", trims, r.log.String())
	}
	if v := c.dataCrypt(); v == nil || v.State != ui.DataCryptDone || !v.Trimmed {
		t.Errorf("after the move, the page: %+v", v)
	}
	r.uninstallFinished()
}
