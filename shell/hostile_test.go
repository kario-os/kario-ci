package shell

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/sandbox"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// The fake apps of the hostile-app tests are this test binary started again
// by the Shell (TestFakeApp); what each does follows from its app id.
const (
	fakeAppEnv   = "PHONE_FAKE_APP"
	fakeChildEnv = "PHONE_FAKE_CHILD"
	fakeAppExec  = "fake-app"
	// Set for the child that measures the descriptors in flight (inflight).
	inflightEnv = "PHONE_FAKE_INFLIGHT"
	// The well-behaved app whose round trips measure how responsive the
	// Shell stays, and the file it writes them to (microseconds, one a line).
	probeID  = "test.probe"
	probeRTT = "rtt"
	// What a fake app writes into its data directory for the test to read.
	fakeChildPID = "child.pid"
	fakeBusy     = "busy"
	fakeStopped  = "stopped"
	fakeDict     = "dict"
	// The requests the reqloop app sends in a tight loop.
	reqloopSent = 510
)

// Bounds the hostile-app tests hold the Shell to, generous enough for a
// loaded CI machine (the measured values are logged).
const (
	maxLoopLatency  = 250 * time.Millisecond
	maxProbeRTT     = 500 * time.Millisecond
	maxHeapGrowth   = 96 << 20
	hostileDuration = 3 * time.Second
)

// TestFakeApp is not a test: run as a child process it plays an app.
func TestFakeApp(t *testing.T) {
	if os.Getenv(fakeAppEnv) == "" {
		t.Skip("helper process")
	}
	if os.Getenv(fakeChildEnv) != "" {
		fakeChild()
	}
	if os.Getenv(inflightEnv) != "" {
		os.Exit(inflightChild())
	}
	if os.Getenv(teeRealEnv) != "" {
		os.Exit(teeApp())
	}
	os.Exit(fakeApp(strings.TrimPrefix(os.Getenv("PHONE_APP_ID"), "test.")))
}

type fakeConn struct {
	uc *net.UnixConn
	rd *bufio.Reader
}

func (f *fakeConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = f.uc.Write(append(b, '\n'))
	return err
}

func (f *fakeConn) raw(s string) error {
	_, err := f.uc.Write([]byte(s))
	return err
}

func (f *fakeConn) recv() (ui.Msg, error) {
	var m ui.Msg
	line, err := f.rd.ReadBytes('\n')
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(line, &m)
}

// hello says hello and waits for start.
func (f *fakeConn) hello() {
	_ = f.send(ui.Msg{T: ui.MsgHello, App: os.Getenv("PHONE_APP_ID"), Proto: ui.Proto})
	for {
		m, err := f.recv()
		if err != nil || m.T == ui.MsgStart {
			return
		}
	}
}

func page(id string, n int) *ui.Screen {
	s := &ui.Screen{ID: id, Title: id}
	for i := range n {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "n" + strconv.Itoa(i), Title: "item " + strconv.Itoa(i),
			Actions: []ui.Action{{ID: "open", Label: "Open", Primary: true}}})
	}
	return s
}

func dataFile(name string) string { return filepath.Join(os.Getenv("PHONE_DATA_DIR"), name) }

// inflight starts a child that plays a sandboxed app (inflightChild); the
// func returned stops it and says the most descriptors this user had in
// flight while it ran (sandbox.MaxFiles+1: more than such an app may pass
// files beside).
func inflight(t *testing.T) func() int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFakeApp$")
	cmd.Env = append(os.Environ(), fakeAppEnv+"=1", inflightEnv+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close() })
	return func() int {
		t.Helper()
		in.Close()
		err := cmd.Wait()
		n, aerr := strconv.Atoi(strings.TrimSpace(out.String()))
		if err != nil || aerr != nil {
			t.Fatalf("measuring the descriptors in flight: %v %q", err, out.String())
		}
		return n
	}
}

// inflightChild measures, until its stdin ends, how many descriptors this
// user has in flight (sent on a Unix socket, not yet received), with an
// app's RLIMIT_NOFILE (phone-sandbox's), and prints the most it saw. The
// kernel refuses to pass a file while the sender's user has more in flight
// than the sender's soft limit, so the count is the lowest soft limit one
// file passes with.
func inflightChild() int {
	most := uint64(sandbox.MaxFiles)
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: most, Max: most}); err != nil {
		fmt.Println(err)
		return 2
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		fmt.Println(err)
		return 2
	}
	null, err := syscall.Open(os.DevNull, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		fmt.Println(err)
		return 2
	}
	var failed error
	passes := func(limit int) bool {
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: uint64(limit), Max: most})
		err := syscall.Sendmsg(pair[0], []byte{0}, syscall.UnixRights(null), nil, 0)
		_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: most, Max: most})
		if err != nil {
			if err != syscall.ETOOMANYREFS {
				failed = err
			}
			return false
		}
		b, oob := make([]byte, 1), make([]byte, syscall.CmsgSpace(4))
		_, oobn, _, _, err := syscall.Recvmsg(pair[1], b, oob, 0)
		if err != nil {
			failed = err
			return true
		}
		msgs, _ := syscall.ParseSocketControlMessage(oob[:oobn])
		for _, m := range msgs {
			fds, _ := syscall.ParseUnixRights(&m)
			for _, fd := range fds {
				syscall.Close(fd)
			}
		}
		return true
	}
	stdin := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(stdin)
	}()
	seen := 0
	for {
		select {
		case <-stdin:
			fmt.Println(seen)
			return 0
		default:
		}
		seen = max(seen, sort.Search(int(most)+1, passes))
		if failed != nil {
			fmt.Println(failed)
			return 2
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func fakeApp(kind string) int {
	if kind == "sdkgo" {
		return sdkGoApp()
	}
	if kind == "sdkimages" {
		return sdkImagesApp()
	}
	if kind == "sdklone" {
		return sdkLoneApp()
	}
	if kind == strings.TrimPrefix(startAsksID, "test.") {
		return startAsksApp()
	}
	if kind == strings.TrimPrefix(ringsID, "test.") {
		return ringsApp()
	}
	if kind == strings.TrimPrefix(lastWordID, "test.") {
		return lastWordApp()
	}
	if kind == strings.TrimPrefix(rebuildsID, "test.") {
		return rebuildsApp()
	}
	if kind == strings.TrimPrefix(draftID, "test.") {
		return draftApp()
	}
	if kind == strings.TrimPrefix(slowSaveID, "test.") {
		return slowSaveApp()
	}
	if kind == strings.TrimPrefix(slowStartID, "test.") {
		return slowStartApp()
	}
	if kind == strings.TrimPrefix(savesID, "test.") || kind == strings.TrimPrefix(savesCallsID, "test.") {
		return savesApp(kind == strings.TrimPrefix(savesCallsID, "test."))
	}
	if kind == strings.TrimPrefix(silentSaveID, "test.") {
		return silentSaveApp()
	}
	fd := os.NewFile(3, "ui")
	if kind == "fork" {
		// A child that inherited the socket writes on after the app exits.
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.Env = append(os.Environ(), fakeChildEnv+"=1")
		cmd.ExtraFiles = []*os.File{fd}
		if err := cmd.Start(); err != nil {
			return 2
		}
		_ = os.WriteFile(dataFile(fakeChildPID), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
		time.Sleep(300 * time.Millisecond)
		return 0
	}
	if kind == "linger" {
		fd.Close()
		time.Sleep(time.Minute)
		return 0
	}
	nc, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		return 2
	}
	f := &fakeConn{uc: nc.(*net.UnixConn), rd: bufio.NewReaderSize(nc, 1<<20)}
	// A collection closes the socket of a connection no longer used (its
	// finalizer): an app sleeping after its last send would hang up, which
	// the Shell answers by killing it connGoneGrace later.
	defer runtime.KeepAlive(f)
	if name, ok := strings.CutPrefix(kind, replayPrefix); ok {
		return replayApp(f, filepath.Join(os.Getenv(replayEnv), name+".jsonl"))
	}
	if strings.HasPrefix(kind, "v1") {
		return fakeV1App(f, kind == "v1both")
	}
	if kind == "version" {
		// A major version this system does not speak.
		_ = f.send(ui.Msg{T: ui.MsgHello, App: os.Getenv("PHONE_APP_ID"), Proto: "phone.ui/1"})
		time.Sleep(time.Minute)
		return 0
	}
	if kind == "screens" {
		return screensApp(f)
	}
	f.hello()
	switch kind {
	case "dict":
		// The input method dictionary TestMain left this process.
		_ = os.WriteFile(dataFile(fakeDict), []byte(os.Getenv(imeDictEnv)), 0o600)
		time.Sleep(time.Minute)
	case "slowchoice":
		// Answers a choice late, as a busy app on a slow phone does, with
		// "replace the top page" (input_test.go).
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 3)})
		for {
			m, err := f.recv()
			if err != nil {
				return 0
			}
			switch {
			case m.T == ui.MsgPing:
				_ = f.send(ui.Msg{T: ui.MsgPong, Value: m.Value})
			case m.T == ui.MsgAction && m.ScreenID == "main":
				_ = f.send(ui.Msg{T: ui.MsgPush, Screen: page("detail", 2)})
			case m.T == ui.MsgAction && m.ScreenID == "detail":
				time.Sleep(300 * time.Millisecond)
				s := page("detail", 2)
				s.Title = "chosen"
				_ = f.send(ui.Msg{T: ui.MsgReplace, Screen: s})
			}
		}
	case "asks":
		// Answers a choice once the Shell has answered a request of its
		// own, as the dialer's page for digits typed on the idle screen
		// waits for its lists; pings wait behind it, as with the SDKs
		// (input_test.go).
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 3)})
		var pings []string
		asking := false
		for {
			m, err := f.recv()
			if err != nil {
				return 0
			}
			switch {
			case m.T == ui.MsgPing && asking:
				pings = append(pings, m.Value)
			case m.T == ui.MsgPing:
				_ = f.send(ui.Msg{T: ui.MsgPong, Value: m.Value})
			case m.T == ui.MsgAction && m.ScreenID == "main":
				asking = true
				_ = f.send(ui.Msg{T: ui.MsgReq, Req: 1, Cap: ui.CapAppSettings})
			case m.T == ui.MsgRes && asking:
				asking = false
				_ = f.send(ui.Msg{T: ui.MsgPush, Screen: page("detail", 2)})
				for _, v := range pings {
					_ = f.send(ui.Msg{T: ui.MsgPong, Value: v})
				}
				pings = nil
			}
		}
	case "deaf":
		// Never answers a ping (input_test.go).
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 3)})
		for {
			if _, err := f.recv(); err != nil {
				return 0
			}
		}
	case "probe":
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 3)})
		out, _ := os.OpenFile(dataFile(probeRTT), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		for req := 1; ; req++ {
			t0 := time.Now()
			if f.send(ui.Msg{T: ui.MsgReq, Req: req, Cap: ui.CapAppSettings}) != nil {
				return 0
			}
			for {
				m, err := f.recv()
				if err != nil {
					return 0
				}
				if m.T == ui.MsgPing {
					_ = f.send(ui.Msg{T: ui.MsgPong, Value: m.Value})
				}
				if m.T == ui.MsgRes && m.Req == req {
					break
				}
			}
			fmt.Fprintln(out, time.Since(t0).Microseconds())
			time.Sleep(20 * time.Millisecond)
		}
	case "flood":
		// Messages cheap to send, read and handle, so that the rate limit
		// is what holds the app back: a 50-row page took the Shell
		// milliseconds to decode under -race on a busy machine, and it
		// read fewer than appMsgRate a second with no limit engaged. The
		// title counts the pairs sent.
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 1)})
		upd := ui.Msg{T: ui.MsgUpdate, Screen: page("main", 1)}
		for i := 0; ; i++ {
			upd.Screen.Title = strconv.Itoa(i)
			if f.send(upd) != nil || f.send(ui.Msg{T: ui.MsgToast, Text: "flood"}) != nil {
				return 0
			}
		}
	case "big":
		// Messages just under the framing limit, as fast as they go.
		text := strings.Repeat("x", wire.MaxLine-200)
		for f.send(ui.Msg{T: ui.MsgToast, Text: text}) == nil {
		}
	case "toolong":
		_ = f.raw(`{"t":"toast","text":"` + strings.Repeat("y", wire.MaxLine+1024))
		time.Sleep(time.Minute)
	case "garbage":
		for i := 0; i < 100; i++ {
			if f.raw("{not json at all\n") != nil {
				return 0
			}
		}
		time.Sleep(time.Minute)
	case "typo":
		// Wrong types and nesting past the decoder's depth are malformed
		// too; nesting within it is a message like any other.
		deep := strings.Repeat("[", 5000) + strings.Repeat("]", 5000)
		_ = f.raw(`{"t":"toast","text":"ok","args":` + deep + "}\n")
		for i := 0; i < 100; i++ {
			_ = f.raw(`{"t":"reset","screen":{"id":"x","body":"not a list"}}` + "\n")
			_ = f.raw(`{"t":"toast","args":` + strings.Repeat("[", 20000) + "\n")
		}
		time.Sleep(time.Minute)
	case "unknown":
		// A newer app's messages: ignored, the app is not ended.
		for i := 0; i < 600; i++ {
			_ = f.send(map[string]any{"t": "future_" + strconv.Itoa(i%3), "x": i})
		}
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("after-unknown", 1)})
		time.Sleep(time.Minute)
	case "noread":
		_ = f.send(ui.Msg{T: ui.MsgReset, Screen: page("main", 1)})
		// The collection a loaded machine runs late, while the app sleeps.
		runtime.GC()
		time.Sleep(time.Minute)
	case "fds":
		// Files an app may not pass: many per message (more than one read
		// takes), and messages claiming files they do not carry. The file
		// passed is a bare descriptor: an *os.File whose Fd alone is used
		// is closed once collected (a collection runs halfway), and the
		// app's own sends would fail (EBADF), not the Shell.
		null, err := syscall.Open(os.DevNull, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			return 2
		}
		// The files wait in flight until the Shell reads them, counted as
		// this user's, which every app of a headless run is: the smallest
		// send buffer queues a few messages, not a socket's worth of
		// files (thousands, more than an app in phone-sandbox may have).
		if err := f.uc.SetWriteBuffer(1); err != nil {
			return 2
		}
		fds := make([]int, 16)
		for i := range fds {
			fds[i] = null
		}
		stopped := func(i int, err error) int {
			_ = os.WriteFile(dataFile(fakeStopped), []byte(fmt.Sprintf("message %d: %v", i, err)), 0o600)
			return 0
		}
		for i := 0; i < 2000; i++ {
			if i == 1000 {
				runtime.GC()
			}
			b, _ := json.Marshal(ui.Msg{T: ui.MsgToast, Text: "fds", FDs: 100})
			if _, _, err := f.uc.WriteMsgUnix(append(b, '\n'), syscall.UnixRights(fds[:1+i%len(fds)]...), nil); err != nil {
				return stopped(i, err)
			}
		}
		if err := f.send(ui.Msg{T: ui.MsgReset, Screen: page("after-fds", 1)}); err != nil {
			return stopped(2000, err)
		}
		time.Sleep(time.Minute)
	case "reqloop":
		// Requests in a tight loop: ones opening a system dialog (one at a
		// time), ones needing the user's consent (one dialog for all), more
		// than may be in flight.
		// The replies are read as fast as they come and counted; the count
		// goes to the file apart, as a reader that stopped for a write per
		// reply would be ended for not reading.
		var busy atomic.Int64
		go func() {
			for {
				m, err := f.recv()
				if err != nil {
					return
				}
				if m.T == ui.MsgRes && m.Err == ui.ErrBusy {
					busy.Add(1)
				}
			}
		}()
		go func() {
			written := int64(0)
			for range time.Tick(20 * time.Millisecond) {
				if n := busy.Load(); n != written {
					_ = os.WriteFile(dataFile(fakeBusy), []byte(strconv.FormatInt(n, 10)), 0o600)
					written = n
				}
			}
		}()
		for req := 1; req <= reqloopSent; req++ {
			cp := ui.CapContacts
			if req <= 10 {
				cp = ui.CapCameraCapture
			}
			_ = f.send(ui.Msg{T: ui.MsgReq, Req: req, Cap: cp})
		}
		time.Sleep(time.Minute)
	}
	return 0
}

// screensApp sends absurd screens: far more nodes than allowed, megabytes
// of text in one node, thousands of actions, a canvas past its limits. It
// encodes them before its hello: under -race on a busy machine the first
// took it 2-3 s, and the attack was over before the Shell had the others.
func screensApp(f *fakeConn) int {
	wide := widePage(100000, 1000000, 600000, 10000, 10000)
	msgs := []ui.Msg{{T: ui.MsgReset, Screen: page("huge", 20000)}, {T: ui.MsgPush, Screen: wide}}
	for i := 0; i < 100; i++ {
		msgs = append(msgs, ui.Msg{T: ui.MsgPush, Screen: page("deep"+strconv.Itoa(i), 1)})
	}
	msgs = append(msgs, ui.Msg{T: ui.MsgPush, Screen: wide})
	var lines [][]byte
	for _, m := range msgs {
		b, _ := json.Marshal(m)
		lines = append(lines, append(b, '\n'))
	}
	f.hello()
	for _, b := range lines {
		_, _ = f.uc.Write(b)
	}
	time.Sleep(time.Minute)
	return 0
}

// widePage is a page with a title, a text and a document of about these
// many bytes, a row with these many actions and a canvas of these many
// shapes.
func widePage(title, text, doc, actions, shapes int) *ui.Screen {
	s := &ui.Screen{ID: "wide", Title: strings.Repeat("T", title)}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Text: strings.Repeat("long text ", text/10)})
	s.Body = append(s.Body, ui.Node{Kind: ui.KindDoc, Text: strings.Repeat("# head\n\n- item **bold**\n", doc/24)})
	acts := ui.Node{Kind: ui.KindItem, ID: "acts", Title: "acts"}
	for i := range actions {
		acts.Actions = append(acts.Actions, ui.Action{ID: "a" + strconv.Itoa(i), Label: "a"})
	}
	s.Body = append(s.Body, acts)
	cv := &ui.Canvas{W: 1 << 20, H: 1 << 20}
	for i := range shapes {
		cv.Ops = append(cv.Ops, ui.DrawOp{Op: "circle", X: i, Y: i, R: 1 << 20, Color: "#ffffff", Fill: true})
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindCanvas, ID: "cv", Canvas: cv})
	return s
}

// fakeChild holds the app's socket after the app exited and writes on.
func fakeChild() {
	f := os.NewFile(3, "ui")
	for {
		if _, err := f.Write([]byte(`{"t":"toast","text":"orphan"}` + "\n")); err != nil {
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// hostileRig is a Shell in this process with fake apps; the test goroutine
// runs its event loop.
type hostileRig struct {
	t      *testing.T
	c      *Core
	gen    int
	state  string
	runDir string
	loop   []time.Duration
	// own: loop's samples less what the loop's thread waited for a CPU
	// meanwhile, taken while loopTid, the thread the loop is locked to
	// (ownLoop), is set.
	own     []time.Duration
	loopTid int
	// held: the loop goroutine's calls, caught meanwhile once a sample had
	// waited heldAfter (what held the loop, for a failure to name).
	heldMu sync.Mutex
	held   []string
	// dumpSize: how long the rig's last dump of all goroutines was (stacks).
	dumpSize int
	// allow: how much more than maxLoopLatency the next attack's loop may
	// take (pageCost).
	allow time.Duration
}

// heldAfter: how long a sample waits before the loop's calls are caught,
// and again each time it has waited as long once more.
const heldAfter = maxLoopLatency / 2

func newHostileRig(t *testing.T, apps map[string]string) *hostileRig {
	t.Helper()
	if testing.Short() {
		t.Skip("hostile apps skipped in -short mode")
	}
	if os.Geteuid() == 0 {
		t.Skip("the fake apps run without phone-sandbox, which root refuses")
	}
	root, mem := t.TempDir(), memTempDir(t)
	appsDir, binDir := filepath.Join(root, "apps"), filepath.Join(root, "bin")
	// The Shell's log and the state are kept in memory, and what runs on
	// the disk (/dev/shm may be noexec). On a phone the log goes to the
	// journal, and slow flash is what a test holds on purpose
	// (holdWrites): beside a busy disk the host's own fsyncs (the storage
	// file's, two a write; the uninstall's, before the app's grace is up)
	// took seconds.
	r := &hostileRig{t: t, state: filepath.Join(mem, "state"), runDir: filepath.Join(mem, "run")}
	fakesLeft(t, filepath.Join(r.state, "apps"))
	for _, d := range []string{appsDir, binDir, r.state, r.runDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\nexec " + strconv.Quote(os.Args[0]) + " -test.run='^TestFakeApp$'\n"
	if err := os.WriteFile(filepath.Join(binDir, fakeAppExec), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	apps[probeID] = ""
	for id, extra := range apps {
		m := `{"id":"` + id + `","name":"` + id + `","exec":"` + fakeAppExec + `"` + extra + `}`
		dir := filepath.Join(appsDir, id)
		_ = os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	logf, err := os.Create(filepath.Join(r.runDir, "shell.log"))
	if err != nil {
		t.Fatal(err)
	}
	// wire's notes about files go there too.
	log.SetOutput(logf)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		logf.Close()
	})
	c, err := New(Config{W: 40, H: 24, AppsDir: appsDir, AppBinDir: binDir, RunDir: r.runDir, StateDir: r.state,
		Log: io.MultiWriter(logf, testLog(t)), FreezeAfter: -1, AppEnv: []string{fakeAppEnv + "=1"}})
	if err != nil {
		t.Fatal(err)
	}
	r.c = c
	// Keys reach the screen instead of waking it.
	c.SetScreenAuto(false)
	useWritten(t, c)
	jobsWritten(t, c)
	usageWritten(t, c)
	t.Cleanup(func() {
		c.Shutdown()
		r.pump(200 * time.Millisecond)
	})
	return r
}

// pump runs the event loop for d, measuring how long a closure posted from
// another goroutine waits for it (a key, a service's answer). The samples
// go to loop while gen, the measurement under way, is the one they were
// taken for: one still queued when the last pump ended waited through
// what the test did before the next (a collection, an app's start).
// While the loop is measured (ownLoop), the goroutine posting the samples
// catches what holds the loop (catchHeld); it has ended when pump returns.
func (r *hostileRig) pump(d time.Duration) {
	stop, ended := make(chan struct{}), make(chan struct{})
	defer func() {
		close(stop)
		<-ended
	}()
	gen, tid := r.gen, r.loopTid
	w := &heldWatch{gid: goroutineID()}
	go func() {
		defer close(ended)
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			if tid != 0 {
				r.catchHeld(w, stop)
			}
			w0, t0 := threadCPUWait(tid), time.Now()
			w.posted = append(w.posted, t0)
			n := int64(len(w.posted))
			select {
			case r.c.ev <- func() {
				w.ran.Store(n)
				if r.gen == gen {
					took := time.Since(t0)
					r.loop = append(r.loop, took)
					if tid != 0 {
						r.own = append(r.own, took-min(took, max(0, threadCPUWait(tid)-w0)))
					}
				}
			}:
			case <-stop:
				return
			}
		}
	}()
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

// until runs the loop until cond holds (checked between events) or d passes.
func (r *hostileRig) until(d time.Duration, cond func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); {
		if cond() {
			return true
		}
		r.pump(20 * time.Millisecond)
	}
	return cond()
}

func (r *hostileRig) app(id string) *App {
	a := r.c.appByID(id)
	if a == nil {
		r.t.Fatalf("no app %s", id)
	}
	return a
}

// fakeAppHello bounds a fake app's start: a new process of this test binary
// (some 50 MB), which a busy machine may first have to read back from the
// disk, seconds at times; one that never says hello still fails.
const fakeAppHello = 30 * time.Second

func (r *hostileRig) launch(id string) *App {
	a := r.app(id)
	r.c.Launch(a, "")
	if !r.until(fakeAppHello, func() bool { return a.ready || !a.running }) {
		r.t.Fatalf("%s did not say hello", id)
	}
	return a
}

func (r *hostileRig) probeRTTs() []time.Duration {
	raw, _ := os.ReadFile(filepath.Join(r.state, "apps", probeID, probeRTT))
	var out []time.Duration
	for _, l := range strings.Fields(string(raw)) {
		if us, err := strconv.Atoi(l); err == nil {
			out = append(out, time.Duration(us)*time.Microsecond)
		}
	}
	return out
}

func quantile(d []time.Duration, q float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[min(len(s)-1, int(q*float64(len(s))))]
}

// threadCPUWait is how long this process's thread tid has waited for a CPU
// so far (its schedstat's second field, added as the thread gets one), 0
// for tid 0 or without schedstat.
func threadCPUWait(tid int) time.Duration {
	if tid == 0 {
		return 0
	}
	raw, _ := os.ReadFile("/proc/self/task/" + strconv.Itoa(tid) + "/schedstat")
	if f := strings.Fields(string(raw)); len(f) >= 2 {
		if ns, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			return time.Duration(ns)
		}
	}
	return 0
}

// ownLoop locks the test's goroutine, which runs the loop, to its thread
// until the returned function is called, so that the loop's samples are
// kept in own too, less what that thread waited for a CPU: on a busy host
// other jobs take the CPU from the loop, which is not the loop standing
// still. A loop blocked or busy itself counts in full.
func (r *hostileRig) ownLoop() func() {
	runtime.LockOSThread()
	r.loopTid, r.own = syscall.Gettid(), nil
	r.heldMu.Lock()
	r.held = nil
	r.heldMu.Unlock()
	// Sizes the catches' dumps.
	r.stacks()
	return func() {
		r.loopTid = 0
		runtime.UnlockOSThread()
	}
}

// heldWatch is what a pump's goroutine posting the samples knows of them:
// the loop's goroutine gid, when each sample was posted, the last the loop
// ran (they run in turn), and the oldest still waiting as it was last
// caught (caught times for it).
type heldWatch struct {
	gid     int64
	posted  []time.Time
	ran     atomic.Int64
	waiting int64
	caught  int
}

// catchHeld notes what the loop's goroutine is doing once the oldest
// sample still waiting has waited heldAfter, and again for each heldAfter
// it waits on: one catch at a time, a dump of all goroutines each, which
// stops the world. A catch for each sample, from timers of their own,
// piled up in a process of thousands of goroutines (the whole package's)
// and none was done when the hold ended. The catch is kept only if the
// sample still waits and the pump goes on once it is done: otherwise the
// loop may have moved on before the dump.
func (r *hostileRig) catchHeld(w *heldWatch, stop <-chan struct{}) {
	oldest := w.ran.Load() + 1
	if oldest > int64(len(w.posted)) {
		return
	}
	if oldest != w.waiting {
		w.waiting, w.caught = oldest, 0
	}
	waited := time.Since(w.posted[oldest-1])
	if waited < time.Duration(w.caught+1)*heldAfter {
		return
	}
	w.caught++
	calls := goroutineCalls(r.stacks(), w.gid)
	select {
	case <-stop:
		return
	default:
	}
	if w.ran.Load() >= oldest {
		return
	}
	r.heldMu.Lock()
	r.held = append(r.held, fmt.Sprintf("%v into a wait: %s", waited.Round(time.Millisecond), calls))
	r.heldMu.Unlock()
}

// stacks is allStacks from a buffer half again as long as the rig's last
// dump: each doubling from allStacks' 1 MiB stops the world for a whole
// dump, and a process of thousands of goroutines took five before its
// dump was whole.
func (r *hostileRig) stacks() []byte {
	buf := make([]byte, max(1<<20, r.dumpSize*3/2))
	for {
		if n := runtime.Stack(buf, true); n < len(buf) {
			r.dumpSize = n
			return buf[:n]
		}
		buf = make([]byte, 2*len(buf))
	}
}

// heldCalls is what held the loop since ownLoop, as catchHeld caught it.
func (r *hostileRig) heldCalls() string {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	if len(r.held) == 0 {
		return "nothing caught"
	}
	return strings.Join(r.held, "; ")
}

func heapInUse() uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapInuse
}

func openFDs() int {
	ents, _ := os.ReadDir("/proc/self/fd")
	return len(ents)
}

func (r *hostileRig) crash(id string) string {
	for _, rec := range r.c.Crashes() {
		if rec.App == id {
			return rec.Reason
		}
	}
	return ""
}

// attack runs one hostile app next to the probe for hostileDuration and
// checks the Shell kept its bounds; it returns the hostile app.
func (r *hostileRig) attack(id string) *App {
	t := r.t
	probe := r.app(probeID)
	before := len(r.probeRTTs())
	heap0, fds0, gor0 := heapInUse(), openFDs(), runtime.NumGoroutine()
	r.loop, r.gen = nil, r.gen+1
	a := r.launch(id)
	r.pump(hostileDuration)
	rtts := r.probeRTTs()[before:]
	heap1 := heapInUse()
	t.Logf("%s: loop latency p50 %v p99 %v max %v (%d samples); probe round trip p50 %v p99 %v (%d); heap %+d KB, fds %+d, goroutines %+d",
		id, quantile(r.loop, .5), quantile(r.loop, .99), quantile(r.loop, 1), len(r.loop),
		quantile(rtts, .5), quantile(rtts, .99), len(rtts), (int64(heap1)-int64(heap0))>>10, openFDs()-fds0, runtime.NumGoroutine()-gor0)
	if p := quantile(r.loop, .99); p > maxLoopLatency+r.allow {
		t.Errorf("%s: the event loop's p99 latency %v is over %v", id, p, maxLoopLatency+r.allow)
	}
	if !probe.running || len(rtts) < 10 {
		t.Errorf("%s: the probe app got %d answers (running %v)", id, len(rtts), probe.running)
	} else if p := quantile(rtts, .99); p > maxProbeRTT {
		t.Errorf("%s: the probe app's p99 round trip %v is over %v", id, p, maxProbeRTT)
	}
	if heap1 > heap0+maxHeapGrowth {
		t.Errorf("%s: the Shell's heap grew by %d MB", id, (heap1-heap0)>>20)
	}
	return a
}

// pageCost is how long the loop takes to have s pushed by the probe app, on
// the machine as it is now.
func (r *hostileRig) pageCost(s *ui.Screen) time.Duration {
	probe := r.app(probeID)
	t0 := time.Now()
	r.c.appMsg(probe, ui.Msg{T: ui.MsgPush, Screen: s})
	d := time.Since(t0)
	r.c.appMsg(probe, ui.Msg{T: ui.MsgPop})
	// A latency sample already queued would count this time as the next
	// attack's.
	r.pump(20 * time.Millisecond)
	return d
}

// drawRounds: how many times the screens attack draws its page and a page
// at the limits each. One draw may pay for more than its page: the first
// after the attack for the allocator and the caches warming up, any for a
// collection's assist or a busy sibling hardware thread.
const drawRounds = 5

// drawCosts draws a's top page and s pushed by the probe app in turn, which
// one first changing every round, each time first with its doc nodes'
// Markdown to parse (as a page's first draw has it) and then again. A draw
// costs the CPU time of the thread drawing (Render's work stays on the
// calling goroutine, locked to its thread meanwhile): on a busy machine one
// page may wait for a CPU through every round while the other finds a quiet
// moment. Round i is [i][0] and [i][1] for a's page, [i][2] and [i][3] for
// s; wall is the same on the clock.
func (r *hostileRig) drawCosts(a *App, s *ui.Screen, rounds int) (cpu, wall [][4]time.Duration) {
	probe := r.app(probeID)
	r.c.appMsg(probe, ui.Msg{T: ui.MsgPush, Screen: s})
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cpu, wall = make([][4]time.Duration, rounds), make([][4]time.Duration, rounds)
	timed := func(i, k int) {
		t0 := time.Now()
		c0, ok0 := threadCPU()
		r.c.Render()
		c1, ok1 := threadCPU()
		wall[i][k] = time.Since(t0)
		cpu[i][k] = wall[i][k]
		if ok0 && ok1 {
			cpu[i][k] = c1 - c0
		}
	}
	draw := func(owner *App, i, k int) {
		r.c.setForeground(owner)
		clear(r.c.docCache)
		timed(i, k)
		timed(i, k+1)
	}
	for i := range rounds {
		if i%2 == 0 {
			draw(a, i, 0)
			draw(probe, i, 2)
		} else {
			draw(probe, i, 2)
			draw(a, i, 0)
		}
	}
	r.c.appMsg(probe, ui.Msg{T: ui.MsgPop})
	return cpu, wall
}

// fakesLeft fails the test if a fake app (or a child of one) with its data
// under dir outlives it, and kills it.
func fakesLeft(t *testing.T, dir string) {
	t.Cleanup(func() {
		var left []int
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			left = left[:0]
			ents, _ := os.ReadDir("/proc")
			for _, e := range ents {
				pid, err := strconv.Atoi(e.Name())
				if err != nil {
					continue
				}
				env, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
				if strings.Contains(string(env), "PHONE_DATA_DIR="+dir+"/") {
					left = append(left, pid)
				}
			}
			if len(left) == 0 {
				return
			}
		}
		for _, pid := range left {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		t.Errorf("%d fake app processes outlived the test: %v", len(left), left)
	})
}

func (r *hostileRig) ended(a *App, d time.Duration) bool {
	return r.until(d, func() bool { return !a.running })
}

// A fake app builds no input method dictionary of its own: under -race that
// took 3 seconds of its start (TestHostileApps/linger allows 3 for it), and
// every one left the file in the temporary directory.
func TestFakeAppBuildsNoDictionary(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{"test.dict": ""})
	a := r.launch("test.dict")
	var got []byte
	if !r.until(5*time.Second, func() bool {
		var err error
		got, err = os.ReadFile(filepath.Join(r.state, "apps", "test.dict", fakeDict))
		return err == nil
	}) {
		t.Fatal("the fake app did not report its dictionary")
	}
	if p := string(got); p != "" && p != os.Getenv(imeDictEnv) {
		t.Fatalf("the fake app built a dictionary of its own: %s", p)
	}
	r.c.kill(a)
	r.ended(a, 5*time.Second)
}

func TestHostileApps(t *testing.T) {
	// Its bounds are on the process's heap, descriptors and event loop
	// too: alone, the tests running in parallel do not count.
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{
		"test.flood": "", "test.big": "", "test.toolong": "", "test.garbage": "", "test.typo": "",
		"test.unknown": "", "test.noread": "", "test.fds": "", "test.screens": "", "test.fork": "",
		"test.linger": "", "test.version": "",
		"test.reqloop": `,"permissions":["camera","contacts"]`,
	})
	r.launch(probeID)
	r.pump(time.Second)
	base := r.probeRTTs()
	t.Logf("baseline: probe round trip p50 %v p99 %v (%d)", quantile(base, .5), quantile(base, .99), len(base))

	t.Run("flood", func(t *testing.T) {
		r.t = t
		t0 := time.Now()
		a := r.attack("test.flood")
		// The limit holds an app back once it is appMsgBurst messages
		// ahead of appMsgRate a second, and lets no more through than
		// that since its start.
		r.until(15*time.Second, func() bool { return !a.running || a.guard.throttled > 0 })
		took, title := time.Since(t0), ""
		if v := a.top(); v != nil {
			title = v.S.Title
		}
		pairs, err := strconv.Atoi(title)
		most := appMsgBurst + appMsgRate*took.Seconds()
		if !a.running || a.guard.throttled == 0 || err != nil {
			t.Fatalf("flooding app: running %v, %d messages throttled, page %q after %v (the limit lets %.0f through)",
				a.running, a.guard.throttled, title, took, most)
		}
		if float64(2*pairs) > most {
			t.Fatalf("flooding app: %d messages handled in %v, over the %.0f the limit lets through", 2*pairs, took, most)
		}
		t.Logf("flood: %d messages handled in %v, %d throttled", 2*pairs, took.Round(time.Millisecond), a.guard.throttled)
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	t.Run("big", func(t *testing.T) {
		r.t = t
		a := r.attack("test.big")
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	for _, tc := range []struct{ id, reason string }{
		{"test.toolong", "a message over 4 MB"},
		{"test.garbage", "16 malformed messages"},
		{"test.typo", "16 malformed messages"},
		{"test.version", `speaks "phone.ui/1"`},
	} {
		t.Run(strings.TrimPrefix(tc.id, "test."), func(t *testing.T) {
			r.t = t
			a := r.attack(tc.id)
			if !r.ended(a, 5*time.Second) {
				t.Fatal("still running")
			}
			if got := r.crash(tc.id); !strings.Contains(got, tc.reason) {
				t.Fatalf("crash record %q, want %q", got, tc.reason)
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		r.t = t
		a := r.attack("test.unknown")
		if !r.until(5*time.Second, func() bool { return a.top() != nil && a.top().S.ID == "after-unknown" }) || !a.running {
			t.Fatalf("an app sending unknown messages: running %v, top %v", a.running, a.top())
		}
		if n := len(a.guard.unknown); n != 3 {
			t.Fatalf("%d unknown types logged, want 3", n)
		}
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	t.Run("fds", func(t *testing.T) {
		r.t = t
		fds0 := openFDs()
		most := inflight(t)
		a := r.attack("test.fds")
		// Its 2000 messages go through the per-app budget: 500 at once,
		// then 250 a second, so 6 s when every one is read.
		if !r.until(15*time.Second, func() bool { return a.top() != nil && a.top().S.ID == "after-fds" }) {
			stopped, _ := os.ReadFile(filepath.Join(r.state, "apps", "test.fds", fakeStopped))
			t.Fatalf("the app passing files stopped being served: running %v, crash %q, its send failing %q",
				a.running, r.crash("test.fds"), stopped)
		}
		if n := openFDs(); n > fds0+8 {
			t.Fatalf("the Shell holds %d more descriptors", n-fds0)
		}
		// The tests beside this one run their apps as this user too, in
		// phone-sandbox: the media part's video could not be passed while
		// this app's files waited to be read (2026-12-09).
		n := most()
		if n > sandbox.MaxFiles/2 {
			t.Fatalf("this user had %d descriptors in flight while the app passed its files: an app in phone-sandbox passes none above %d",
				n, sandbox.MaxFiles)
		}
		t.Logf("fds: at most %d descriptors in flight", n)
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	t.Run("noread", func(t *testing.T) {
		r.t = t
		a := r.launch("test.noread")
		event := ui.Msg{T: ui.MsgEvent, Event: "test", Value: strings.Repeat("e", 4096)}
		t0 := time.Now()
		for i := 0; i < 2000 && a.running && a.guard.violation == ""; i++ {
			a.send(event)
			r.pump(time.Millisecond)
		}
		t.Logf("noread: %d events queued without blocking in %v", appOutQueue, time.Since(t0).Round(time.Millisecond))
		if !r.ended(a, 5*time.Second) || !strings.Contains(r.crash("test.noread"), "not reading") {
			t.Fatalf("an app that never reads: running %v, crash %q", a.running, r.crash("test.noread"))
		}
	})
	t.Run("reqloop", func(t *testing.T) {
		r.t = t
		a := r.attack("test.reqloop")
		perms := func() (n int) {
			for _, o := range r.c.overlays {
				if _, ok := o.(*permOverlay); ok {
					n++
				}
			}
			return n
		}
		busy := func() string {
			b, _ := os.ReadFile(filepath.Join(r.state, "apps", "test.reqloop", fakeBusy))
			return string(b)
		}
		// A busy machine may still be reading the loop's requests (the
		// Shell slows an app down to its rate): what counts is where they
		// settle, every one past those in flight refused at once.
		refused := strconv.Itoa(reqloopSent - appMaxPending)
		if !r.until(15*time.Second, func() bool { return perms() == 2 && a.waiting == appMaxPending && busy() == refused }) {
			t.Fatalf("requests in a tight loop: %d consent dialogs, %d waiting, %q refused busy; running %v, crash %q",
				perms(), a.waiting, busy(), a.running, r.crash("test.reqloop"))
		}
		busy0 := busy()
		t.Logf("reqloop: two consent dialogs (camera, contacts), %d requests waiting, %s refused busy", a.waiting, busy0)
		r.c.Key(Named(KeyEsc))
		r.c.Key(Named(KeyEsc))
		if !r.until(5*time.Second, func() bool { return a.waiting == 0 }) {
			t.Fatalf("%d requests still waiting after both dialogs were answered", a.waiting)
		}
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	t.Run("screens", func(t *testing.T) {
		r.t = t
		// The limits cut the wide page to one at them, which the loop may
		// take as long as such a page takes it on this machine now (under
		// -race 0.15 s on four quiet cores, a second with 32 busy processes
		// on them), twice that next to the decoding of the others.
		atLimits := widePage(maxNodeField, maxNodeText, maxDocText, maxNodeActions, ui.MaxCanvasOps)
		r.allow = 2 * r.pageCost(atLimits)
		defer func() { r.allow = 0 }()
		t.Logf("screens: a page at the limits takes the loop %v", r.allow/2)
		a := r.attack("test.screens")
		// The stack is full before the last push, a wide page, is decoded:
		// until then its top is a page of one row.
		r.until(raceScale*15*time.Second, func() bool { return len(a.stack) == maxStackDepth && a.top().S.ID == "wide" })
		if len(a.stack) != maxStackDepth || a.top().S.ID != "wide" || len(a.stack[0].S.Body) != maxScreenNodes {
			t.Fatalf("stack %d, first page %d nodes, top page %q", len(a.stack), len(a.stack[0].S.Body), a.top().S.ID)
		}
		cpu, wall := r.drawCosts(a, atLimits, drawRounds)
		least := cpu[0]
		for i, d := range cpu {
			w := wall[i]
			t.Logf("screens: round %d: absurd %v %v, at the limits %v %v (on the clock %v %v, %v %v)",
				i+1, d[0], d[1], d[2], d[3], w[0], w[1], w[2], w[3])
			for k := range least {
				least[k] = min(least[k], d[k])
			}
		}
		first, again, refFirst, refAgain := least[0], least[1], least[2], least[3]
		t.Logf("screens: absurd page drawn in %v, again in %v; a page at the limits in %v, again in %v (the least of %d rounds)",
			first, again, refFirst, refAgain, drawRounds)
		// Cut, it costs what a page at the limits does; 3x is for what the machine's load still adds to the least of the rounds.
		if first > 3*refFirst || again > 3*refAgain {
			t.Errorf("drawing the absurd page takes at least %v, then %v: over 3 times a page at the limits (%v, %v)", first, again, refFirst, refAgain)
		}
		r.c.kill(a)
		r.ended(a, 5*time.Second)
	})
	t.Run("fork", func(t *testing.T) {
		r.t = t
		a := r.launch("test.fork")
		if !r.ended(a, 5*time.Second) {
			t.Fatal("an app whose child holds its socket still counts as running")
		}
		raw, _ := os.ReadFile(filepath.Join(r.state, "apps", "test.fork", fakeChildPID))
		pid, _ := strconv.Atoi(string(raw))
		if pid == 0 || !r.until(3*time.Second, func() bool { return !processAlive(pid) }) {
			t.Fatalf("the app's child %d outlived it", pid)
		}
	})
	t.Run("linger", func(t *testing.T) {
		r.t = t
		a := r.app("test.linger")
		r.c.Launch(a, "")
		t0 := time.Now()
		if !r.ended(a, connGoneGrace+3*time.Second) {
			t.Fatal("an app that closed its socket keeps running")
		}
		t.Logf("linger: ended %v after its start", time.Since(t0).Round(time.Millisecond))
	})
	r.t = t
	if !r.app(probeID).running {
		t.Fatal("the probe app did not survive the hostile ones")
	}
}
