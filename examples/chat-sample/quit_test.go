package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"golang.org/x/sys/unix"
)

// What is saved while the writer writes a batch's logs (the draft kept as
// the app leaves the screen, a message for another chat) goes into the
// same write: one summary for all of it, all of it there after a restart.
func TestSavedWhileWritingCommitsOnce(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() {
		cv := c.find("zhangsan")
		c.enter(cv)
		c.app.Push(c.chatScreen(cv))
		c.action(sdkAction("chat:zhangsan", "compose", "changed", "see you at eight"))
	})
	c.store.flush()

	var summaries atomic.Int32
	var armed atomic.Bool
	held, release := make(chan struct{}), make(chan struct{})
	defer func(w func(string, []byte, fs.FileMode) error, b func()) { writeFile, beforeCommit = w, b }(writeFile, beforeCommit)
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if filepath.Base(p) == summaryName {
			summaries.Add(1)
		}
		return write(p, data, perm)
	}
	beforeCommit = func() {
		if armed.CompareAndSwap(true, false) {
			close(held)
			<-release
		}
	}
	armed.Store(true)
	onLoop(c, func() { c.add(c.find("zhangsan"), "zhangsan", "one more thing", "", false) })
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the message's batch was not written")
	}
	onLoop(c, func() {
		c.keepDraft()
		c.add(c.find("lisi"), "lisi", "and one for Li Si", "", false)
	})
	close(release)
	c.store.close()
	if n := summaries.Load(); n != 1 {
		t.Errorf("%d summaries written for a message and what was saved while its log was written, want 1", n)
	}

	c, _, msgs = startedIn(t, dir)
	drain(msgs)
	var ls *convo
	onLoop(c, func() {
		zs := c.find("zhangsan")
		if zs.draft != "see you at eight" || zs.last().text != "one more thing" {
			t.Errorf("after a restart, Zhang San's draft %q and last message %q", zs.draft, zs.last().text)
		}
		ls = c.find("lisi")
	})
	if got := titles(c, ls); len(got) != 3 || got[2] != "and one for Li Si" {
		t.Errorf("after a restart, Li Si's messages %q", got)
	}
}

// The low-memory cleanup tells a background app it is stopping, ends the
// connection and kills the app if it still runs a second later (docs/22
// §5), its wait for a CPU left out (docs/17 §5.5). Asked while a
// message's batch is being written, the draft kept as it left the screen
// right after, on a disk where each sync takes 250 ms, the app (main, in
// a process of its own) ends by itself within that second, and the
// message and the draft are both on the disk. The second is the app's
// own: on its clock, from the stop coming in to main returning; the
// host's start of the process, end of the test binary and the parent's
// wait for it are not the app's.
func TestStoppingEndsWithinTheGrace(t *testing.T) {
	const grace, slowSync = time.Second, 250 * time.Millisecond
	if dir, ok := inChild("stopping"); ok {
		w := relayStop()
		slowDisk(dir, slowSync, w)
		main()
		w.ended()
		return
	}
	// The slow disk is slowDisk's alone: a busy host's own fsyncs, which
	// take up to seconds, are not the app's.
	dir := memTempDir(t)
	seeded := &chat{app: &sdk.App{DataDir: dir}}
	seeded.load(openStore(filepath.Join(dir, "chat")))
	seeded.store.close()

	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell, appEnd := wire.New(os.NewFile(uintptr(fds[1]), "shell")), os.NewFile(uintptr(fds[0]), "app")
	defer shell.Close()
	out, said, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	// A program built with -race sleeps a second before it exits.
	cmd.Env = append(os.Environ(), childEnv+"=stopping", childDirEnv+"="+dir,
		"PHONE_UI_FD=3", "PHONE_DATA_DIR="+dir, "PHONE_APP_ID=com.example.chat", ui.EnvChatServer+"=",
		"GORACE="+strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	cmd.ExtraFiles, cmd.Stdout, cmd.Stderr = []*os.File{appEnd}, said, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	appEnd.Close()
	said.Close()
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	line := func(want string) {
		t.Helper()
		end := time.After(10 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("the app ended before %q", want)
				}
				if l == want {
					return
				}
			case <-end:
				t.Fatalf("no %q from the app", want)
			}
		}
	}
	from := make(chan ui.Msg, 64)
	go func() {
		defer close(from)
		for {
			var m ui.Msg
			if shell.Recv(&m) != nil {
				return
			}
			from <- m
		}
	}()
	await := func(why string, ok func(ui.Msg) bool) {
		t.Helper()
		end := time.After(10 * time.Second)
		for {
			select {
			case m, open := <-from:
				if !open {
					t.Fatalf("%s: the app ended", why)
				}
				if ok(m) {
					return
				}
			case <-end:
				t.Fatal(why)
			}
		}
	}
	send := func(m ui.Msg) {
		t.Helper()
		if err := shell.Send(m); err != nil {
			t.Fatal(err)
		}
	}

	send(ui.Msg{T: ui.MsgStart})
	await("no list", func(m ui.Msg) bool { return m.T == ui.MsgReset })
	send(ui.Msg{T: ui.MsgAction, ScreenID: "list", Node: "c:zhangsan", Action: ui.EventOpen})
	await("no chat", func(m ui.Msg) bool { return m.T == ui.MsgPush && m.Screen != nil && m.Screen.ID == "chat:zhangsan" })
	send(ui.Msg{T: ui.MsgAction, ScreenID: "chat:zhangsan", Node: "compose", Action: "changed", Value: "see you at eight"})
	// Opening the chat saved its read position; with that write at its
	// summary, the message is a write of its own.
	line("SYNC " + summaryName)
	drain(from)
	push, _ := json.Marshal(ui.PushEvent{ID: "p1", Data: `{"type":"msg","peer":"zhangsan","text":"one more thing"}`})
	send(ui.Msg{T: ui.MsgEvent, Event: "push", Value: string(push)})
	line("LOGS")
	send(ui.Msg{T: ui.MsgLifecycle, State: ui.StateBackground})
	asked := time.Now()
	send(ui.Msg{T: ui.MsgEvent, Event: ui.EventStopping})
	if err := shell.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		took := time.Since(asked).Round(time.Millisecond)
		if err != nil {
			t.Fatalf("the app ended %v after it was asked to: %v", took, err)
		}
		own, how := time.Duration(-1), ""
		for l := range lines {
			if f := strings.SplitN(l, " ", 3); len(f) == 3 && f[0] == "ENDED" {
				ns, _ := strconv.ParseInt(f[1], 10, 64)
				own, how = time.Duration(ns), f[2]
			}
		}
		switch {
		case own < 0:
			t.Errorf("the app ended %v after it was asked to, and did not say when the stop came", took)
		case own >= grace:
			t.Errorf("%s, past the %v grace: it would have been killed (the test saw it end %v after it asked)", how, grace, took)
		default:
			t.Logf("%s (the test saw it end %v after it asked)", how, took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the app has not ended 10 s after it was asked to")
	}

	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() {
		zs := c.find("zhangsan")
		if zs.draft != "see you at eight" || zs.last().text != "one more thing" {
			t.Errorf("after the end, Zhang San's draft %q and last message %q", zs.draft, zs.last().text)
		}
	})
}

// slowDisk has each sync of the store in dir take d longer, each said on
// standard output first: the summary's and its directory's (SYNC and the
// name), and the logs' (LOGS: the wait between a batch's logs and its
// summary, when the logs grew). The logs' wait lasts until the app has
// handled the stop as well: the draft it keeps going to the background is
// to be saved while the batch's logs are written, however late a loaded
// host lets the app run.
func slowDisk(dir string, d time.Duration, w *stopWatch) {
	statefile.WatchSyncs(func(path string) {
		fmt.Println("SYNC", filepath.Base(path))
		w.sync("sync "+filepath.Base(path), d)
		time.Sleep(d)
	})
	logs := func() (n int64) {
		ents, _ := os.ReadDir(filepath.Join(dir, "chat", "msgs"))
		for _, e := range ents {
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return n
	}
	seen := logs()
	beforeCommit = func() {
		if n := logs(); n != seen {
			seen = n
			fmt.Println("LOGS")
			w.sync("logs", d)
			time.Sleep(d)
			w.stopHandled()
		}
	}
}

// memTempDir is a temporary directory in memory where /dev/shm is a tmpfs,
// else t.TempDir().
func memTempDir(t *testing.T) string {
	t.Helper()
	var st unix.Statfs_t
	if unix.Statfs("/dev/shm", &st) != nil || st.Type != unix.TMPFS_MAGIC {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/dev/shm", "kario-chat-test-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// stopWatch is the child's clock from the stop coming in to main
// returning: what its threads waited for a CPU, the syncs of the slow disk
// in that time, and when each step came, from the batch's logs on.
type stopWatch struct {
	mu     sync.Mutex
	came   time.Time     // the stop
	wait   time.Duration // cpuWait then
	syncs  [][2]time.Time
	steps  []string
	at     []time.Time
	states chan struct{} // a state the app handed over
}

func (w *stopWatch) step(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if what == "logs" || len(w.steps) > 0 {
		w.steps, w.at = append(w.steps, what), append(w.at, time.Now())
	}
}

// sync notes a sync of the slow disk, as long as it is meant to take.
func (w *stopWatch) sync(what string, d time.Duration) {
	w.step(what)
	now := time.Now()
	w.mu.Lock()
	w.syncs = append(w.syncs, [2]time.Time{now, now.Add(d)})
	w.mu.Unlock()
}

// stopHandled waits until the app has handed over its state twice: as it
// went to the background (before it kept the draft) and as it was told it
// is stopping.
func (w *stopWatch) stopHandled() {
	for range 2 {
		select {
		case <-w.states:
		case <-time.After(10 * time.Second):
			return
		}
	}
}

// ended says on standard output how much of its own time the app took
// after the stop: its clock's time less all its wait for a CPU, the
// host's doing (the Shell leaves out up to a second of it), but never
// less than the slow disk's syncs meanwhile. The wait is all threads'
// together, and one waiting while the writer waits for the disk does not
// hold up the end.
func (w *stopWatch) ended() {
	w.step("main")
	end, wait := time.Now(), cpuWait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.came.IsZero() {
		return
	}
	wall := end.Sub(w.came)
	waited := min(wait-w.wait, wall)
	var disk time.Duration
	for _, s := range w.syncs {
		from, to := s[0], s[1]
		if from.Before(w.came) {
			from = w.came
		}
		if to.After(end) {
			to = end
		}
		disk += max(0, to.Sub(from))
	}
	own := max(wall-waited, disk)
	ms := func(d time.Duration) time.Duration { return d.Round(time.Millisecond) }
	var steps []string
	for i, s := range w.steps {
		steps = append(steps, fmt.Sprintf("%s %v", s, ms(w.at[i].Sub(w.came))))
	}
	fmt.Printf("ENDED %d the app ended %v of its own time after the stop came (%v on its clock, %v of it waiting for a CPU, %v the disk's syncs; from the stop: %s)\n",
		own, ms(own), ms(wall), ms(waited), ms(disk), strings.Join(steps, ", "))
}

// relayStop puts a relay between the app and the Shell on the fd sdk.New
// takes, which notes when ui.EventStopping comes in and each state the app
// hands over (ui.MsgState). It carries no files.
func relayStop() *stopWatch {
	w := &stopWatch{states: make(chan struct{}, 8)}
	conn := func(fd int) net.Conn {
		f := os.NewFile(uintptr(fd), "relay")
		defer f.Close()
		c, err := net.FileConn(f)
		if err != nil {
			panic(err)
		}
		return c
	}
	fd, _ := strconv.Atoi(os.Getenv("PHONE_UI_FD"))
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		panic(err)
	}
	up, err := syscall.Dup(fd)
	if err != nil {
		panic(err)
	}
	shell, app := conn(up), conn(fds[1])
	// The app's end replaces the Shell's on the fd PHONE_UI_FD names, which
	// stays open until then so that nothing else takes its number; the
	// environment stays as it came (sdktest's TestAppTestsStartAppsWithNew).
	if err := unix.Dup2(fds[0], fd); err != nil {
		panic(err)
	}
	syscall.Close(fds[0])
	relay := func(from, to net.Conn, saw func(ui.Msg)) {
		r := bufio.NewReader(from)
		for {
			l, err := r.ReadBytes('\n')
			var m ui.Msg
			if json.Unmarshal(l, &m) == nil {
				saw(m)
			}
			if _, werr := to.Write(l); err != nil || werr != nil {
				_ = to.(*net.UnixConn).CloseWrite()
				return
			}
		}
	}
	go relay(shell, app, func(m ui.Msg) {
		if m.T == ui.MsgEvent && m.Event == ui.EventStopping {
			wait := cpuWait()
			w.mu.Lock()
			w.came, w.wait = time.Now(), wait
			w.mu.Unlock()
		}
	})
	go relay(app, shell, func(m ui.Msg) {
		if m.T == ui.MsgState {
			w.step("state")
			select {
			case w.states <- struct{}{}:
			default:
			}
		}
	})
	return w
}

// cpuWait is how long this process's threads have waited for a CPU in all,
// read as the Shell reads an app's without a cgroup: the second field of
// each one's schedstat.
func cpuWait() time.Duration {
	dir := "/proc/self/task"
	ents, _ := os.ReadDir(dir)
	var sum time.Duration
	for _, e := range ents {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "schedstat"))
		if f := strings.Fields(string(raw)); err == nil && len(f) >= 2 {
			if ns, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				sum += time.Duration(ns)
			}
		}
	}
	return sum
}
