package shell

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
)

// onceRenderer is a renderer that takes the handshake at its first start
// and exits at the first frame, and exits at once at every start after
// that; each start adds a line to the file returned.
func onceRenderer(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	renderer, starts := filepath.Join(dir, "renderer"), filepath.Join(dir, "starts")
	script := "#!/bin/sh\n[ -e " + starts + " ] && { echo >>" + starts + "; exit 4; }\necho >" + starts + "\nread hello\n" +
		"echo '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"once\"},\"features\":[\"snap\"]}'\nread frame\nexit 1\n"
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return renderer, starts
}

// restartTold is what RunFrames told restarted, with the renderer it had
// then.
type restartTold struct {
	name string
	err  error
}

// watchRig is a Shell in the device mode's loop (RunFrames) on renderer,
// fallback behind it, with the waits between starts short and rendererGone
// 3 s. What RunFrames tells restarted comes on the first channel; the
// second closes once RunFrames has returned.
func watchRig(t *testing.T, renderer, fallback string) (*Core, <-chan restartTold, <-chan struct{}) {
	t.Helper()
	saved := [3]time.Duration{crashBackoff, startPauseMax, rendererGone}
	crashBackoff, startPauseMax, rendererGone = 100*time.Millisecond, 400*time.Millisecond, 3*time.Second
	t.Cleanup(func() { crashBackoff, startPauseMax, rendererGone = saved[0], saved[1], saved[2] })
	apps := t.TempDir()
	_ = os.MkdirAll(filepath.Join(apps, "x"), 0o755)
	_ = os.WriteFile(filepath.Join(apps, "x", "manifest.json"), []byte(`{"id": "com.test.x", "name": "x", "exec": "true"}`), 0o644)
	c, err := New(Config{W: 40, H: 24, AppsDir: apps, RunDir: t.TempDir(), StateDir: t.TempDir(), Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := DeviceByID("bar-t9")
	w, err := WatchRenderer(c, dev, renderer, fallback)
	if err != nil {
		c.Shutdown()
		t.Fatal(err)
	}
	told := make(chan restartTold, 64)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		w.RunFrames(func(err error) { told <- restartTold{w.G.Info().Name, err} })
	}()
	t.Cleanup(func() {
		c.Post(func() { c.quit = true })
		<-ended
		w.G.Close()
		c.Shutdown()
	})
	return c, told, ended
}

// A renderer that does not start again is started again and again, each
// wait twice the one before up to startPauseMax, the loop turning
// meanwhile, and RunFrames gives up only once the Shell has gone
// rendererGone without one. Before, it gave up at the first start that
// failed, and phone-shell ended every app on its way out.
func TestRendererThatDoesNotStartIsTriedAgain(t *testing.T) {
	if !alone(t) {
		return
	}
	log := screenLogTo(t)
	renderer, starts := onceRenderer(t)
	count := func() int {
		raw, _ := os.ReadFile(starts)
		return strings.Count(string(raw), "\n")
	}
	began := time.Now()
	c, told, ended := watchRig(t, renderer, "")
	for end := time.Now().Add(5 * time.Second); count() < 4 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		select {
		case <-ended:
			t.Fatalf("RunFrames returned %s after the renderer's first start, after %d starts: %v",
				time.Since(began).Round(time.Millisecond), count(), (<-told).err)
		default:
		}
	}
	turned := make(chan struct{})
	c.Post(func() { close(turned) })
	select {
	case <-turned:
	case <-time.After(time.Second):
		t.Error("the loop did not turn while it waited to start the renderer again")
	}
	var r restartTold
	select {
	case r = <-told:
	case <-time.After(rendererGone + 10*time.Second):
		t.Fatalf("RunFrames did not give up within %s", rendererGone+10*time.Second)
	}
	took := time.Since(began)
	if r.err == nil || !strings.Contains(r.err.Error(), "no renderer for") {
		t.Fatalf("RunFrames told %v, want the error it gave up with", r.err)
	}
	if took < rendererGone || took > rendererGone+3*time.Second {
		t.Errorf("gave up %s after the renderer's first start, want just over rendererGone (%s)", took.Round(time.Millisecond), rendererGone)
	}
	var pauses []time.Duration
	for _, line := range strings.Split(log.String(), "\n") {
		if _, after, ok := strings.Cut(line, "; trying again in "); ok {
			d, err := time.ParseDuration(after)
			if err != nil {
				t.Fatalf("%q: %v", line, err)
			}
			pauses = append(pauses, d)
		}
	}
	if len(pauses) < 3 || pauses[0] != 100*time.Millisecond || pauses[1] != 200*time.Millisecond || pauses[2] != 400*time.Millisecond {
		t.Errorf("waited %v between starts, want 100ms, 200ms, 400ms and on", pauses)
	}
	for _, d := range pauses {
		if d > startPauseMax {
			t.Errorf("waited %s between starts, more than startPauseMax (%s): %v", d, startPauseMax, pauses)
		}
	}
	if n := count(); n < len(pauses)+2 {
		t.Errorf("%d starts for %d waits", n, len(pauses))
	}
}

// A start that fails counts as a crash: at maxCrashes the Shell moves to
// the fallback renderer, as for one that keeps crashing. Before, the first
// start that failed ended RunFrames.
func TestRendererThatDoesNotStartMovesToTheFallback(t *testing.T) {
	if !alone(t) {
		return
	}
	renderer, _ := onceRenderer(t)
	_, told, _ := watchRig(t, renderer, fakeRenderer(t, "steady", false))
	select {
	case r := <-told:
		if r.err != nil || r.name != "steady" {
			t.Fatalf("started %q again (%v), want the fallback", r.name, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the fallback renderer was not started")
	}
}

// readyLine is a stand-in renderer's ready, as name.
func readyLine(name string) string {
	return "echo '{\"t\":\"ready\",\"proto\":\"phone.frame/1\",\"renderer\":{\"name\":\"" + name + "\"},\"features\":[\"snap\"]}'\n"
}

// scriptRenderer is a stand-in renderer that runs script in sh.
func scriptRenderer(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "renderer")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// loopProbe has c's loop run a post every 20 ms until the function it
// returns is called, which says the longest the loop took to run one.
func loopProbe(c *Core) func() time.Duration {
	quit, worst := make(chan struct{}), make(chan time.Duration, 1)
	go func() {
		var most time.Duration
		defer func() { worst <- most }()
		for {
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
			}
			began, turned := time.Now(), make(chan struct{})
			c.Post(func() { close(turned) })
			select {
			case <-turned:
			case <-quit:
			}
			most = max(most, time.Since(began))
		}
	}()
	return func() time.Duration {
		close(quit)
		return <-worst
	}
}

// The loop keeps turning while the renderer is started again: one that
// crashes at once three times, so that the next start waits crashBackoff,
// and then takes 2 s to answer the hello. Before, each start ran on the
// loop, which stood meanwhile (up to 10 s a try, twice when the GPU path
// failed): an incoming call's ring and screen, alarms, the ANR and freeze
// timers and the apps' messages waited.
func TestRendererStartKeepsTheLoopTurning(t *testing.T) {
	if !alone(t) {
		return
	}
	starts := filepath.Join(t.TempDir(), "starts")
	renderer := scriptRenderer(t, "echo >>"+starts+"\nn=$(wc -l <"+starts+")\nread hello\n[ $n -gt 3 ] && sleep 2\n"+readyLine("slow")+
		"[ $n -le 3 ] && { read frame; exit 1; }\nwhile read l; do :; done\n")
	c, told, _ := watchRig(t, renderer, "")
	stop := loopProbe(c)
	for n := 2; n <= 4; n++ {
		select {
		case r := <-told:
			if r.err != nil {
				stop()
				t.Fatalf("start %d: %v", n, r.err)
			}
		case <-time.After(20 * time.Second):
			stop()
			t.Fatalf("start %d did not come", n)
		}
	}
	worst := stop()
	if raw, _ := os.ReadFile(starts); strings.Count(string(raw), "\n") != 4 {
		t.Errorf("%d starts, want 4", strings.Count(string(raw), "\n"))
	}
	if worst > 200*time.Millisecond {
		t.Errorf("the loop took up to %s to run a post while the renderer started again", worst.Round(time.Millisecond))
	}
}

// A renderer whose output ended while its process runs on (its stdout
// closed) is killed and reaped before the next one starts: on the panel
// the next could not take the display beside it. Before, it was left
// running, and the next one started beside it.
func TestRendererWhoseOutputEndedIsGoneFirst(t *testing.T) {
	if !alone(t) {
		return
	}
	dir := t.TempDir()
	pids, beside := filepath.Join(dir, "pids"), filepath.Join(dir, "beside")
	renderer := scriptRenderer(t, "for p in $(cat "+pids+" 2>/dev/null); do [ -e /proc/$p ] && echo $p >>"+beside+"; done\n"+
		"echo $$ >>"+pids+"\nn=$(wc -l <"+pids+")\nread hello\n"+readyLine("mute")+
		"[ $n -eq 1 ] && { read frame; exec sleep 30 >&-; }\nwhile read l; do :; done\n")
	_, told, _ := watchRig(t, renderer, "")
	raw, err := os.ReadFile(pids)
	if err != nil {
		t.Fatal(err)
	}
	first := strings.TrimSpace(strings.Split(string(raw), "\n")[0])
	t.Cleanup(func() {
		// Left running, it is a child of this process still.
		stat, err := os.ReadFile("/proc/" + first + "/stat")
		if err != nil {
			return
		}
		f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		if pid, _ := strconv.Atoi(first); len(f) > 1 && f[1] == strconv.Itoa(os.Getpid()) && pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	select {
	case r := <-told:
		if r.err != nil {
			t.Fatal(r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the renderer was not started again")
	}
	if raw, _ := os.ReadFile(beside); len(raw) > 0 {
		t.Errorf("the renderer whose output ended (pid %s) still ran as the next one started", strings.TrimSpace(string(raw)))
	}
	if _, err := os.Stat("/proc/" + first); err == nil {
		t.Errorf("the renderer whose output ended (pid %s) is still there", first)
	}
}

// Ten crashes of the renderer leave the Shell holding no more descriptors
// than it had: the one that died is closed (its side socket, its pipes),
// and gui.log is the renderer's alone once it runs. Before, each start
// left gui.log and the socket open until the garbage collector found them.
func TestRendererCrashesLeaveNoDescriptor(t *testing.T) {
	if !alone(t) {
		return
	}
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	c, told, _ := watchRig(t, scriptRenderer(t, "read hello\n"+readyLine("steady")+"while read l; do :; done\n"), "")
	pid := func() (p int) {
		_ = c.onLoop(func() error { p = c.gui.Pid(); return nil })
		return p
	}
	time.Sleep(300 * time.Millisecond)
	fds := openFDs()
	const crashes = 10
	for n := 1; n <= crashes; n++ {
		if err := syscall.Kill(pid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		select {
		case r := <-told:
			if r.err != nil {
				t.Fatalf("crash %d: %v", n, r.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("not started again after crash %d", n)
		}
	}
	time.Sleep(300 * time.Millisecond)
	logPath, err := filepath.EvalSymlinks(filepath.Join(c.cfg.RunDir, "gui.log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := fdsOn(logPath); n != 0 {
		t.Errorf("the Shell holds gui.log %d times after %d crashes", n, crashes)
	}
	if n := openFDs() - fds; n > 2 {
		t.Errorf("the Shell holds %d more descriptors after %d crashes", n, crashes)
	}
}

// highestFD is the highest descriptor this process has open.
func highestFD() int {
	ents, _ := os.ReadDir("/proc/self/fd")
	top := 0
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err == nil {
			top = max(top, n)
		}
	}
	return top
}

// A start that fails for want of descriptors, at whichever step (the side
// socket, either pipe, gui.log, the fork), closes what it had opened.
// Before, a pipe that could not be made left the side socket pair open,
// and a fork that failed gui.log.
func TestRendererStartShortOfDescriptorsLeavesNone(t *testing.T) {
	if !alone(t) {
		return
	}
	c := &Core{cfg: Config{RunDir: t.TempDir()}, log: log.New(io.Discard, "", 0)}
	dev, _ := DeviceByID("bar-t9")
	renderer := fakeRenderer(t, "steady", false)
	// What the runtime opens once (its poller, pidfd's probe) is open
	// before the count.
	g, _, err := launchRenderer(c, renderer, dev, os.Environ(), false)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// Holes below the highest descriptor would give a start more than it
	// is allowed past it.
	var fill []*os.File
	defer func() {
		for _, f := range fill {
			_ = f.Close()
		}
	}()
	for top := highestFD(); ; {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		fill = append(fill, f)
		if int(f.Fd()) >= top {
			break
		}
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		t.Fatal(err)
	}
	failed := 0
	for spare := 0; ; spare++ {
		if spare > 32 {
			t.Fatal("the renderer did not start with 32 descriptors to spare")
		}
		before := openFDs()
		cut := lim
		cut.Cur = uint64(highestFD() + 1 + spare)
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &cut); err != nil {
			t.Fatal(err)
		}
		g, _, err := launchRenderer(c, renderer, dev, os.Environ(), false)
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
			t.Fatal(err)
		}
		if err == nil {
			g.Close()
			break
		}
		failed++
		if n := openFDs() - before; n != 0 {
			t.Errorf("a start with %d descriptors to spare failed (%v) and left %d open", spare, err, n)
		}
	}
	if failed < 6 {
		t.Errorf("%d starts failed before one had descriptors enough, want one at each step", failed)
	}
}

// A renderer that started off the loop while the language changed is
// started again in the new one: the change asked the renderer before,
// which had died, to start again. The one asked to quit is reaped as one
// that crashed is; before, it was left a zombie, its pipes and side
// socket open.
func TestRendererStartedAsTheLanguageChangedStartsAgain(t *testing.T) {
	if !alone(t) {
		return
	}
	dir := t.TempDir()
	langs, pids, slow := filepath.Join(dir, "langs"), filepath.Join(dir, "pids"), filepath.Join(dir, "slow")
	renderer := scriptRenderer(t, "echo \"$PHONE_LANG\" >>"+langs+"\necho $$ >>"+pids+"\nread hello\n[ -e "+slow+" ] && { rm -f "+slow+"; sleep 1; }\n"+readyLine("lang")+
		"while read l; do case $l in *'\"quit\"'*) exit 0 ;; esac; done\n")
	c, told, _ := watchRig(t, renderer, "")
	was, to := i18n.Lang(), i18n.English
	if was == to {
		to = i18n.Spanish
	}
	t.Cleanup(func() { i18n.SetLang(was) })
	if err := os.WriteFile(slow, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var pid int
	_ = c.onLoop(func() error { pid = c.gui.Pid(); return nil })
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	lines := func() []string {
		raw, _ := os.ReadFile(langs)
		return strings.Fields(string(raw))
	}
	for end := time.Now().Add(5 * time.Second); len(lines()) < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the renderer was not started again")
		}
	}
	_ = c.onLoop(func() error {
		i18n.SetLang(to)
		c.restartForLanguage()
		return nil
	})
	for n := 2; n <= 3; n++ {
		select {
		case r := <-told:
			if r.err != nil {
				t.Fatalf("start %d: %v", n, r.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("start %d did not come", n)
		}
	}
	if got := lines(); len(got) != 3 || got[1] != was || got[2] != to {
		t.Fatalf("the renderer started in %v, want %s, %s and then %s", got, was, was, to)
	}
	raw, _ := os.ReadFile(pids)
	if quit := strings.Fields(string(raw)); len(quit) != 3 {
		t.Errorf("pids %q, want 3", quit)
	} else if stat, err := os.ReadFile("/proc/" + quit[1] + "/stat"); err == nil {
		t.Errorf("the renderer asked to quit is still there: %s", strings.TrimSpace(string(stat)))
	}
}
