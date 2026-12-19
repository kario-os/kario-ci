package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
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
// §5). Asked while a message's batch is being written, the draft kept as
// it left the screen right after, on a disk where each sync takes 250 ms,
// the app (main, in a process of its own) ends by itself within that
// second, and the message and the draft are both on the disk.
func TestStoppingEndsWithinTheGrace(t *testing.T) {
	const grace, slowSync = time.Second, 250 * time.Millisecond
	if dir, ok := inChild("stopping"); ok {
		slowDisk(dir, slowSync)
		main()
		return
	}
	dir := t.TempDir()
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
		if took >= grace {
			t.Errorf("the app ended %v after it was asked to, past the %v grace: it would have been killed", took, grace)
		} else {
			t.Logf("the app ended %v after it was asked to", took)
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
// summary, when the logs grew).
func slowDisk(dir string, d time.Duration) {
	statefile.WatchSyncs(func(path string) {
		fmt.Println("SYNC", filepath.Base(path))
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
			time.Sleep(d)
		}
	}
}
