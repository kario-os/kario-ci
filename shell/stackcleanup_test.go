package shell

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
)

// fileTime is how filesIn and removeStack write a time.
const fileTime = "15:04:05.000"

// filesIn lists what is under dir, a line each: its path in dir, its size
// and when it last changed.
func filesIn(dir string) string {
	const most = 50
	var b strings.Builder
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if p == dir {
			return err
		}
		if n++; n > most {
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(dir, p)
		var info fs.FileInfo
		if err == nil {
			info, err = d.Info()
		}
		switch {
		case err != nil:
			fmt.Fprintf(&b, "  %s: %v\n", rel, err)
		case d.IsDir():
			fmt.Fprintf(&b, "  %s/ %s\n", rel, info.ModTime().Format(fileTime))
		default:
			fmt.Fprintf(&b, "  %s %d B %s\n", rel, info.Size(), info.ModTime().Format(fileTime))
		}
		return nil
	})
	switch {
	case n > most:
		fmt.Fprintf(&b, "  and more\n")
	case n == 0:
		return "  nothing\n"
	}
	return b.String()
}

// goneOrLater closes release once dir is gone, or after a moment if it
// stays: a write it holds then goes on as the stack is removed, or before
// a removal that waits for it.
func goneOrLater(dir string, release chan struct{}) {
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if _, err := os.Lstat(dir); err != nil {
			break
		}
	}
	close(release)
}

// The stack of TestSelftestScenario's sms part did not go (night pass
// 231: "remove the stack: unlinkat .../state/shell: directory not empty"):
// the part's last case uninstalls an app, and the services' forgets of it
// write state/shell/svc-forget.json off the loop as each service answers.
// Shutdown does not wait for them (a forget cut off is owed at the next
// start), and the stack was removed while they wrote. Now the removal
// waits: a forget phone-keystored answers only after Shutdown is on the
// disk before the stack goes, and nothing is left of the stack. Before,
// the forget wrote the file again in the stack removed.
func TestStackRemovalWaitsForTheServicesForgets(t *testing.T) {
	r := newSvcRig(t)
	r.startAll()
	c, _ := r.boot(time.Hour)
	a := r.install(c, "1.0")
	if !waitTrue(func() bool { return !owedBy(c, svc.Keystored, cutID) && !owedBy(c, svc.Nfcd, cutID) }) {
		t.Fatal("the services did not forget the id at its first install")
	}
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	r.mu.Lock()
	r.before = func(service, method string) {
		if service == svc.Keystored && method == svc.KeyForget {
			select {
			case asked <- struct{}{}:
			default:
			}
			<-answer
		}
	}
	r.mu.Unlock()
	c.removeHere(a)
	select {
	case <-asked:
	case <-time.After(raceScale * time.Minute):
		t.Fatal("phone-keystored was not asked to forget the app")
	}
	if !waitTrue(func() bool { return !owedBy(c, svc.Pushd, cutID) && !owedBy(c, svc.Nfcd, cutID) }) {
		t.Fatal("phone-pushd and phone-nfcd did not forget the app")
	}
	c.Shutdown()
	root := r.ph.root
	go goneOrLater(root, answer)
	if err := removeStack(root, c, raceScale*time.Minute); err != nil {
		t.Fatal(err)
	}
	if !waitTrue(func() bool { return !owedBy(c, svc.Keystored, cutID) }) {
		t.Fatal("phone-keystored's answer was not taken")
	}
	if _, err := os.Lstat(root); err == nil {
		t.Fatalf("left of the stack once phone-keystored's forget was written:\n%s", filesIn(root))
	}
}

// A crash record still being written when Shutdown's wait for it is over
// (a disk whose fsyncs take seconds) is written before the stack goes,
// and Shutdown says it left it. Before, Shutdown returned without a word
// and the record was written again in the stack removed.
func TestStackRemovalWaitsForACrashRecord(t *testing.T) {
	root := t.TempDir()
	run, err := os.MkdirTemp("", "stackcleanup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := filepath.Join(root, "apps", "test.still")
	_ = os.MkdirAll(app, 0o755)
	if err := os.WriteFile(filepath.Join(app, "manifest.json"), []byte(`{"id":"test.still","name":"Still","exec":"none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: logs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Shutdown)
	saved := writeCrashes
	t.Cleanup(func() { writeCrashes = saved })
	writing, release := make(chan struct{}, 1), make(chan struct{})
	writeCrashes = func(path string, data []byte, perm fs.FileMode) error {
		select {
		case writing <- struct{}{}:
		default:
		}
		<-release
		return statefile.Write(path, data, perm)
	}
	c.recordCrash(&App{M: &Manifest{ID: "com.example.a", Name: "Alpha"}}, "exit status 2")
	<-writing
	c.Shutdown()
	if want := "shutdown: crash records still being written after 2s"; !strings.Contains(logs.String(), want) {
		t.Errorf("no %q in the log:\n%s", want, logs)
	}
	go goneOrLater(root, release)
	if err := removeStack(root, c, raceScale*time.Minute); err != nil {
		t.Fatal(err)
	}
	c.crashWrites.flush(raceScale * time.Minute)
	if _, err := os.Lstat(root); err == nil {
		t.Fatalf("left of the stack once the crash record was written:\n%s", filesIn(root))
	}
}

// A stack that does not go says why: the Shell's writers still writing
// once the wait is over, and what is left in it, with sizes and times.
func TestStackRemovalSaysWhatIsLeft(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes from a directory it may not write")
	}
	root := t.TempDir()
	shell := filepath.Join(root, "state", "shell")
	if err := os.MkdirAll(shell, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shell, "kept.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shell, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shell, 0o700) })
	c := &Core{}
	c.crashWrites.writing = true
	err := removeStack(root, c, 50*time.Millisecond)
	if err == nil {
		t.Fatal("the stack went")
	}
	for _, want := range []string{"crash records still writing after 50ms", "state/shell/kept.json 3 B ", "state/shell/ "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in: %v", want, err)
		}
	}
}
