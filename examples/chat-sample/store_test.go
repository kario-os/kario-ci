package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The tests run again in a child process to be killed (SIGKILL) at a
// point they say on their standard output.
const (
	childEnv    = "KARIO_CHAT_STORE_CHILD"
	childDirEnv = "KARIO_CHAT_STORE_DIR"
)

// inChild: this is the child the test started, which plays role in dir.
func inChild(role string) (string, bool) {
	return os.Getenv(childDirEnv), os.Getenv(childEnv) == role
}

// killedAt runs the test again as role on dir and kills it with SIGKILL
// once it printed mark.
func killedAt(t *testing.T, role, dir, mark string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), childEnv+"="+role, childDirEnv+"="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	seen := make(chan bool, 1)
	var said strings.Builder
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			said.WriteString(sc.Text() + "\n")
			if sc.Text() == mark {
				seen <- true
				return
			}
		}
		seen <- false
	}()
	select {
	case ok := <-seen:
		if !ok {
			_ = cmd.Wait()
			t.Fatalf("the child ended before %s:\n%s", mark, said.String())
		}
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("no %s from the child", mark)
	}
	_ = cmd.Process.Signal(syscall.SIGKILL)
	_ = cmd.Wait()
}

// onLoop runs f on the app's loop and waits for it.
func onLoop(c *chat, f func()) {
	done := make(chan struct{})
	c.app.Post(func() { f(); close(done) })
	<-done
}

func sdkAction(screen, node, action, value string) sdk.ActionEvent {
	return sdk.ActionEvent{Screen: screen, Node: node, Action: action, Value: value}
}

func drain(msgs <-chan ui.Msg) {
	go func() {
		for range msgs {
		}
	}()
}

func titles(c *chat, cv *convo) []string {
	var out []string
	onLoop(c, func() {
		for _, n := range c.chatScreen(cv).Body {
			if strings.HasPrefix(n.ID, "m:") {
				out = append(out, n.Title)
			}
		}
	})
	return out
}

// 10 000 messages received (some with a server id and sequence number) are
// all there, in order, after the process is killed and starts again, and
// the sample chats are not added a second time.
func TestTenThousandMessagesSurviveAKill(t *testing.T) {
	const n = 10000
	if dir, ok := inChild("fill"); ok {
		c, _, msgs := startedIn(t, dir)
		drain(msgs)
		onLoop(c, func() {
			cv := c.find("zhangsan")
			for i := range n {
				m := &message{from: cv.id, text: fmt.Sprintf("message %d", i)}
				if i%2 == 0 {
					m.sid, m.seq = fmt.Sprintf("s%d", i), int64(1000+i)
				}
				c.addMsg(cv, m, false)
			}
		})
		c.store.flush()
		fmt.Println("STORED")
		select {}
	}
	dir := t.TempDir()
	killedAt(t, "fill", dir, "STORED")
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	var chats int
	var cv *convo
	onLoop(c, func() { chats, cv = len(c.convos), c.find("zhangsan") })
	if chats != 4 || cv == nil {
		t.Fatalf("%d chats after the restart, Zhang San's %v", chats, cv)
	}
	got := titles(c, cv)
	if len(got) != n+3 || got[3] != "message 0" || got[len(got)-1] != fmt.Sprintf("message %d", n-1) {
		t.Fatalf("%d messages after the restart (want %d), from %q to %q", len(got), n+3, got[3], got[len(got)-1])
	}
	onLoop(c, func() {
		for i, m := range cv.msgs[3:] {
			wantSID, wantSeq := "", int64(0)
			if i%2 == 0 {
				wantSID, wantSeq = fmt.Sprintf("s%d", i), int64(1000+i)
			}
			if m.text != fmt.Sprintf("message %d", i) || m.sid != wantSID || m.seq != wantSeq || m.id <= cv.msgs[i+2].id {
				t.Errorf("message %d: %+v", i, m)
				return
			}
		}
		if cv.unread != n {
			t.Errorf("%d unread, want %d", cv.unread, n)
		}
	})
}

// Opening the list reads the summary and no chat's log; opening a chat
// reads its log, that one only.
func TestListReadsOnlyTheSummary(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() {
		for _, cv := range c.convos {
			for i := range 50 {
				c.add(cv, cv.id, fmt.Sprintf("%s %d", cv.id, i), "", false)
			}
		}
	})
	c.store.close()

	var mu sync.Mutex
	var reads []string
	note := func(path string) {
		mu.Lock()
		defer mu.Unlock()
		reads = append(reads, strings.TrimPrefix(path, dir+"/"))
	}
	defer func(r func(string) ([]byte, error), o func(string) (*os.File, error)) { readFile, openFile = r, o }(readFile, openFile)
	readFile = func(p string) ([]byte, error) { note(p); return os.ReadFile(p) }
	openFile = func(p string) (*os.File, error) { note(p); return os.Open(p) }
	c, _, msgs = startedIn(t, dir)
	list := until(t, msgs, "no list", func(m ui.Msg) bool { return m.T == ui.MsgReset })
	mu.Lock()
	first := slices.Clone(reads)
	mu.Unlock()
	if !slices.Equal(first, []string{"chat/chats.json"}) {
		t.Fatalf("opening the list read %q", first)
	}
	var subs []string
	for _, n := range list.Screen.Body {
		subs = append(subs, n.Subtitle)
	}
	if !slices.Contains(subs, "lisi 49") || !slices.Contains(subs, "zhangsan 49") {
		t.Fatalf("the list from the summary: %q", subs)
	}
	drain(msgs)
	var log string
	onLoop(c, func() {
		cv := c.find("lisi")
		log = "chat/msgs/" + cv.log
		c.enter(cv)
		c.chatScreen(cv)
	})
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(reads, []string{"chat/chats.json", log}) {
		t.Fatalf("opening Li Si's chat read %q, want %s besides the summary", reads[1:], log)
	}
}

// texts are the messages of the chat as a restarted app shows them.
func textsAfterRestart(t *testing.T, dir, chat string) []string {
	t.Helper()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	var cv *convo
	onLoop(c, func() { cv = c.find(chat) })
	defer c.store.close()
	return titles(c, cv)
}

// A process killed after a message went into its chat's log but before the
// summary counted it starts again on the state before: without it, and the
// next message follows the last one counted. A record a crash cut short in
// mid-write is dropped the same way.
func TestCrashBetweenTwoWrites(t *testing.T) {
	var armed atomic.Bool
	if dir, ok := inChild("between"); ok {
		beforeCommit = func() {
			if armed.Load() {
				fmt.Println("BETWEEN")
				select {}
			}
		}
		c, _, msgs := startedIn(t, dir)
		drain(msgs)
		onLoop(c, func() { c.add(c.find("lisi"), "lisi", "before", "", false) })
		c.store.flush()
		armed.Store(true)
		onLoop(c, func() {
			cv := c.find("lisi")
			cv.pinned = true
			c.add(cv, "lisi", "after", "", false)
		})
		select {}
	}
	dir := t.TempDir()
	killedAt(t, "between", dir, "BETWEEN")
	var sum summary
	raw, _ := os.ReadFile(filepath.Join(dir, "chat", summaryName))
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sum.Chats, func(c chatSum) bool { return c.ID == "lisi" })
	logPath := filepath.Join(dir, "chat", "msgs", sum.Chats[i].Log)
	if fi, err := os.Stat(logPath); err != nil || fi.Size() <= sum.Chats[i].Size {
		t.Fatalf("the log was not written past the summary's %d bytes: %v %v", sum.Chats[i].Size, fi, err)
	}
	if sum.Chats[i].Pinned || sum.Chats[i].Last.Text != "before" {
		t.Fatalf("the summary has the second write: %+v", sum.Chats[i])
	}
	want := []string{"I emailed you the contract", "Remember to reply before you leave work today", "before"}
	if got := textsAfterRestart(t, dir, "lisi"); !slices.Equal(got, want) {
		t.Fatalf("after the crash: %q, want %q", got, want)
	}

	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"id":999,"from":"lisi","te`)
	f.Close()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() { c.add(c.find("lisi"), "lisi", "next", "", false) })
	c.store.close()
	if got := textsAfterRestart(t, dir, "lisi"); !slices.Equal(got, append(want, "next")) {
		t.Fatalf("after a torn record and one more message: %q", got)
	}
}

// Deleted messages make the log written anew once they are as many as
// those left; killed between the new log and the summary, the app starts
// on the old log, and the new one is removed.
func TestCompaction(t *testing.T) {
	var armed atomic.Bool
	logs := func(dir string) []string {
		ents, _ := os.ReadDir(filepath.Join(dir, "chat", "msgs"))
		var out []string
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return out
	}
	fill := func(c *chat, deletes int) {
		onLoop(c, func() {
			cv := c.find("team")
			for i := range 100 {
				c.add(cv, "wangwu", fmt.Sprintf("m%d", i), "", false)
			}
			for range deletes {
				c.deleteMsg(cv, cv.msgs[1])
			}
		})
	}
	if dir, ok := inChild("compact"); ok {
		beforeCommit = func() {
			if armed.Load() {
				fmt.Println("BETWEEN")
				select {}
			}
		}
		c, _, msgs := startedIn(t, dir)
		drain(msgs)
		fill(c, compactAt-1)
		c.store.flush()
		armed.Store(true)
		onLoop(c, func() { cv := c.find("team"); c.deleteMsg(cv, cv.msgs[1]) })
		select {}
	}

	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	fill(c, compactAt)
	c.store.close()
	got := textsAfterRestart(t, dir, "team")
	if len(got) != 101-compactAt || got[1] != fmt.Sprintf("m%d", compactAt) {
		t.Fatalf("after %d deletes: %d messages, %q", compactAt, len(got), got[:2])
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "chat", summaryName))
	var sum summary
	json.Unmarshal(raw, &sum)
	for _, cs := range sum.Chats {
		if cs.ID == "team" && (cs.Dead != 0 || cs.Log != "4.log") {
			t.Errorf("the team's log after the compaction: %+v", cs)
		}
	}
	if l := logs(dir); len(l) != 4 || slices.Contains(l, "2.log") {
		t.Errorf("logs after the compaction: %q", l)
	}

	dir = t.TempDir()
	killedAt(t, "compact", dir, "BETWEEN")
	if l := logs(dir); len(l) != 5 {
		t.Fatalf("the new log is not there beside the old: %q", l)
	}
	if got := textsAfterRestart(t, dir, "team"); len(got) != 101-(compactAt-1) {
		t.Fatalf("after a crash in the compaction: %d messages, want %d", len(got), 101-(compactAt-1))
	}
	if l := logs(dir); len(l) != 4 || slices.Contains(l, "4.log") {
		t.Errorf("the compaction's log a crash left is still there: %q", l)
	}
}

// A store a newer version wrote is left as it is, byte for byte: nothing
// is seeded, saved or swept, and the list says so.
func TestNewerStoreKept(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"chat/chats.json":    `{"version":2,"chats":[{"id":"zhangsan","name":"Zhang San","shards":[1,2]}]}`,
		"chat/msgs/0.log":    `{"chat":{"id":"zhangsan"}}` + "\n" + `{"id":1,"text":"from the future"}` + "\n",
		"chat/msgs/x.future": "kept",
	}
	for name, data := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600)
	}
	c, _, msgs := startedIn(t, dir)
	list := until(t, msgs, "no list", func(m ui.Msg) bool { return m.T == ui.MsgReset })
	if !shows(list, "newer version of this app") || len(list.Screen.Body) != 1 {
		t.Fatalf("the list: %+v", list.Screen.Body)
	}
	drain(msgs)
	onLoop(c, func() {
		c.pushData(ui.PushEvent{}, []byte(`{"type":"msg","peer":"zhangsan","text":"hi"}`))
		c.convos = append(c.convos, &convo{id: "new", name: "New", loaded: true})
		c.add(c.convos[0], "new", "a message", "", false)
	})
	c.store.flush()
	c.store.close()
	found := map[string]string{}
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			raw, _ := os.ReadFile(p)
			found[strings.TrimPrefix(p, dir+"/")] = string(raw)
		}
		return nil
	})
	if len(found) != len(files) {
		t.Errorf("files after the start: %q", found)
	}
	for name, data := range files {
		if found[name] != data {
			t.Errorf("%s: %q, was %q", name, found[name], data)
		}
	}
}

// A draft, the read position and the unread counts are there again after
// a restart, and the list shows the draft.
func TestDraftAndReadPositionKept(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	var read int
	onLoop(c, func() {
		cv := c.find("zhangsan")
		c.enter(cv)
		c.app.Push(c.chatScreen(cv))
		c.action(sdkAction("chat:zhangsan", "compose", "changed", "see you at eight"))
		c.popped("chat:zhangsan")
		read = cv.read
	})
	c.store.close()
	c, _, msgs = startedIn(t, dir)
	list := until(t, msgs, "no list", func(m ui.Msg) bool { return m.T == ui.MsgReset })
	if !slices.ContainsFunc(list.Screen.Body, func(n ui.Node) bool { return n.Subtitle == "[Draft] see you at eight" }) {
		t.Fatalf("the list after the restart: %+v", list.Screen.Body)
	}
	drain(msgs)
	onLoop(c, func() {
		zs, ls := c.find("zhangsan"), c.find("lisi")
		if zs.read != read || zs.read != zs.latest.id || ls.unread != 2 || ls.read != 0 {
			t.Errorf("Zhang San read up to %d (was %d, the last %d), Li Si %d unread, read up to %d", zs.read, read, zs.latest.id, ls.unread, ls.read)
		}
		c.enter(zs)
		if s := c.chatScreen(zs); s.Body[len(s.Body)-1].Value != "see you at eight" {
			t.Errorf("the input: %+v", s.Body[len(s.Body)-1])
		}
		c.action(sdkAction("chat:zhangsan", "compose", "send", "see you at eight"))
		if zs.draft != "" {
			t.Errorf("the draft after sending: %q", zs.draft)
		}
	})
}

// The loop does not wait for the disk: with the writer stuck in a write,
// messages still go in; they are all written once the disk answers.
func TestWriterNeverBlocksTheLoop(t *testing.T) {
	var stuck atomic.Bool
	release := make(chan struct{})
	defer func(w func(string, []byte, fs.FileMode) error) { writeFile = w }(writeFile)
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if stuck.Load() {
			<-release
		}
		return write(p, data, perm)
	}
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	c.store.flush()
	stuck.Store(true)
	t0 := time.Now()
	onLoop(c, func() {
		for i := range 200 {
			c.add(c.find("lisi"), "lisi", fmt.Sprintf("m%d", i), "", false)
		}
	})
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("200 messages took %v with the writer stuck", d)
	}
	stuck.Store(false)
	close(release)
	c.store.close()
	if got := textsAfterRestart(t, dir, "lisi"); len(got) != 202 || got[201] != "m199" {
		t.Fatalf("%d messages written, the last %q", len(got), got[len(got)-1])
	}
}

// A write the full disk refused has the system say so (storage.full), once
// until a write goes through again; the messages stay and are written once
// there is room.
func TestStoreFullTold(t *testing.T) {
	var full atomic.Bool
	var refused atomic.Int32
	defer func(w func(string, []byte, fs.FileMode) error) { writeFile = w }(writeFile)
	write := writeFile
	writeFile = func(p string, data []byte, perm fs.FileMode) error {
		if full.Load() {
			refused.Add(1)
			return &fs.PathError{Op: "write", Path: p, Err: syscall.ENOSPC}
		}
		return write(p, data, perm)
	}
	waitFor := func(why string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(why)
			}
		}
	}
	const said = "Storage full: free some space"
	answer, _ := json.Marshal(ui.StorageFullRes{Text: said})
	dir := t.TempDir()
	c, shell, msgs := startedIn(t, dir)
	c.store.flush()
	full.Store(true)
	onLoop(c, func() { c.add(c.find("lisi"), "me", "on my way", "", false) })
	req := until(t, msgs, "the full disk not told", func(m ui.Msg) bool { return m.T == ui.MsgReq && m.Cap == ui.CapStorageFull })
	_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: req.Req, OK: true, Data: answer})
	until(t, msgs, "the system's sentence not shown", func(m ui.Msg) bool { return m.T == ui.MsgToast && m.Text == said })

	var asked atomic.Int32
	go func() {
		for m := range msgs {
			if m.T == ui.MsgReq && m.Cap == ui.CapStorageFull {
				asked.Add(1)
				_ = shell.Send(ui.Msg{T: ui.MsgRes, Req: m.Req, OK: true, Data: answer})
			}
		}
	}()
	n := refused.Load()
	onLoop(c, func() { c.add(c.find("lisi"), "me", "m2", "", false) })
	waitFor("the second message not tried", func() bool { return refused.Load() > n })
	full.Store(false)
	c.store.flush()
	onLoop(c, func() {})
	if a := asked.Load(); a != 0 {
		t.Fatalf("told %d more times while still full", a)
	}

	full.Store(true)
	onLoop(c, func() { c.add(c.find("lisi"), "me", "m3", "", false) })
	waitFor("full again after a write went through, not told", func() bool { return asked.Load() == 1 })
	full.Store(false)
	c.store.flush()
	c.store.close()
	got := textsAfterRestart(t, dir, "lisi")
	if len(got) < 3 || !slices.Equal(got[len(got)-3:], []string{"on my way", "m2", "m3"}) {
		t.Fatalf("written: %q", got)
	}
}

// A chat shown over the list (a tombstone's, a notification's) has its
// messages read before the list goes out, so the two pages come one right
// after the other: a key the Shell held lands on the chat, not the list.
func TestChatPageMadeBeforeTheList(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	c.store.close()
	release := make(chan struct{})
	var stall atomic.Bool
	defer func(o func(string) (*os.File, error)) { openFile = o }(openFile)
	openFile = func(p string) (*os.File, error) {
		if stall.Load() {
			<-release
		}
		return os.Open(p)
	}
	c, _, msgs = startedIn(t, dir)
	until(t, msgs, "no list", func(m ui.Msg) bool { return m.T == ui.MsgReset })
	stall.Store(true)
	c.app.Post(func() { c.show(c.find("zhangsan")) })
	select {
	case m := <-msgs:
		t.Fatalf("%s sent while the chat's messages were being read", m.T)
	case <-time.After(300 * time.Millisecond):
	}
	stall.Store(false)
	close(release)
	if m := <-msgs; m.T != ui.MsgReset {
		t.Fatalf("first %s, want the list", m.T)
	}
	if m := <-msgs; m.T != ui.MsgPush || m.Screen.ID != "chat:zhangsan" {
		t.Fatalf("after the list %s %v, want the chat", m.T, m.Screen)
	}
	// The pages came over a socket, which orders nothing for the race
	// detector: the loop's read of openFile must come before it is put back.
	onLoop(c, func() {})
}

// A log that is gone or shorter than its summary counts is written anew,
// not appended to at an offset past its end.
func TestShortLogWrittenAnew(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	c.store.close()
	raw, _ := os.ReadFile(filepath.Join(dir, "chat", summaryName))
	var sum summary
	json.Unmarshal(raw, &sum)
	for _, cs := range sum.Chats {
		if cs.ID == "lisi" {
			os.Truncate(filepath.Join(dir, "chat", "msgs", cs.Log), 10)
		}
	}
	c, _, msgs = startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() { c.add(c.find("lisi"), "lisi", "after the cut", "", false) })
	c.store.close()
	if got := textsAfterRestart(t, dir, "lisi"); !slices.Equal(got, []string{"after the cut"}) {
		t.Fatalf("Li Si's messages: %q", got)
	}
}

// A summary that does not read is set aside and made again from the logs.
func TestDamagedSummaryRebuilt(t *testing.T) {
	dir := t.TempDir()
	c, _, msgs := startedIn(t, dir)
	drain(msgs)
	onLoop(c, func() { c.add(c.find("lisi"), "lisi", "kept in the log", "", false) })
	c.store.close()
	path := filepath.Join(dir, "chat", summaryName)
	raw, _ := os.ReadFile(path)
	os.WriteFile(path, raw[:len(raw)/2], 0o600)
	c, _, msgs = startedIn(t, dir)
	drain(msgs)
	var names []string
	var ls *convo
	onLoop(c, func() {
		for _, cv := range c.convos {
			names = append(names, cv.name)
		}
		ls = c.find("lisi")
	})
	slices.Sort(names)
	if !slices.Equal(names, []string{"File Transfer", "Li Si", "Product team (5)", "Zhang San"}) {
		t.Fatalf("chats from the logs: %q", names)
	}
	if got := titles(c, ls); len(got) != 3 || got[2] != "kept in the log" {
		t.Fatalf("Li Si's messages from the log: %q", got)
	}
	if kept, _ := os.ReadFile(path + ".damaged"); !bytes.Equal(kept, raw[:len(raw)/2]) {
		t.Errorf("the damaged summary was not set aside")
	}
}
