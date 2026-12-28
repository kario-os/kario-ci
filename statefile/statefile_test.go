package statefile

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

type state struct {
	Limit int    `json:"limit"`
	Name  string `json:"name"`
}

// partWriter writes the first half of what it is given to the temporary
// file, then stop decides what happens.
type partWriter struct {
	*os.File
	stop func() error
}

func (w partWriter) Write(p []byte) (int, error) {
	n, err := w.File.Write(p[:len(p)/2])
	if err != nil {
		return n, err
	}
	return n, w.stop()
}

func withPartWriter(t *testing.T, stop func() error) {
	saved := createTemp
	createTemp = func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		return partWriter{File: f, stop: stop}, nil
	}
	t.Cleanup(func() { createTemp = saved })
}

func readState(t *testing.T, path string) (state, bool) {
	t.Helper()
	var st state
	bak, err := ReadJSON(path, &st)
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	return st, bak
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func TestWriteGivesTheModeAndReplacesALink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "state.json")
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	if err := Write(path, []byte(`{"limit":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v, %v", st.Mode(), err)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := Write(link, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(other); string(raw) != "other" {
		t.Fatalf("written through the link: %q", raw)
	}
	if st, _ := os.Lstat(link); !st.Mode().IsRegular() {
		t.Fatalf("link not replaced: %v", st.Mode())
	}
}

// A write that fails half way (a full disk) leaves the old file and its
// copy whole and no temporary file behind.
func TestFailedWriteLeavesTheOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteKeep(path, []byte(`{"limit":30,"name":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	withPartWriter(t, func() error { return syscall.ENOSPC })
	if err := Write(path, []byte(`{"limit":60,"name":"new"}`), 0o600); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Write: %v", err)
	}
	if err := WriteKeep(path, []byte(`{"limit":60,"name":"new"}`), 0o600); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("WriteKeep: %v", err)
	}
	if st, bak := readState(t, path); st != (state{30, "old"}) || bak {
		t.Fatalf("after the failed writes: %+v (from the copy %v)", st, bak)
	}
	if got := strings.Join(entries(t, dir), " "); got != "state.json state.json.bak" {
		t.Fatalf("left in the directory: %s", got)
	}
}

// Writes counts every write begun: those that went through, those that
// failed before their temporary file was there (a read-only file system),
// WriteKeep's two; reads and removals are not writes.
func TestWritesCountsTheWritesBegun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	n := Writes()
	if err := Write(path, []byte(`{"limit":30}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteKeep(path, []byte(`{"limit":60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := createTemp
	createTemp = func(string, string) (tempFile, error) { return nil, syscall.EROFS }
	t.Cleanup(func() { createTemp = saved })
	if err := Write(path, []byte(`{"limit":90}`), 0o600); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("Write: %v", err)
	}
	createTemp = saved
	readState(t, path)
	if err := Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := Writes() - n; got != 4 {
		t.Fatalf("%d writes counted, want 4", got)
	}
}

// A writer killed in mid-write (as by a power cut or SIGKILL) leaves the
// old file whole: the child writes half the new file and waits on its
// standard input, then is killed.
func TestKilledWriterLeavesTheOldFile(t *testing.T) {
	if path := os.Getenv("STATEFILE_KILLED_CHILD"); path != "" {
		withPartWriter(t, func() error {
			os.Stdout.WriteString("half\n")
			_, _ = io.Copy(io.Discard, os.Stdin)
			return errors.New("not killed")
		})
		_ = WriteKeep(path, []byte(`{"limit":60,"name":"new"}`), 0o600)
		os.Exit(3)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteKeep(path, []byte(`{"limit":30,"name":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledWriterLeavesTheOldFile$")
	cmd.Env = append(os.Environ(), "STATEFILE_KILLED_CHILD="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if line != "half\n" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the child said %q, %v", line, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("the child ended with %v", err)
	}
	tmps := 0
	for _, name := range entries(t, dir) {
		if strings.HasSuffix(name, ".tmp") {
			tmps++
		}
	}
	if tmps != 1 {
		t.Fatalf("the killed write left %d temporary files: %v", tmps, entries(t, dir))
	}
	if st, bak := readState(t, path); st != (state{30, "old"}) || bak {
		t.Fatalf("after the kill: %+v (from the copy %v)", st, bak)
	}
	if err := WriteKeep(path, []byte(`{"limit":60,"name":"new"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, _ := readState(t, path); st != (state{60, "new"}) {
		t.Fatalf("written after the kill: %+v", st)
	}
	if got := strings.Join(entries(t, dir), " "); got != "state.json state.json.bak" {
		t.Fatalf("left after the next write: %s", got)
	}
}

// A write takes away the temporary files of its own file that a killed
// writer left, and nothing else: not another file's, not names that only
// look like one, not a directory, not a temporary file another write of
// this process has open.
func TestWriteSweepsAKilledWritersTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	stale := []string{".state.json.123456.tmp", ".state.json.bak.42.tmp"}
	foreign := []string{".other.json.77.tmp", ".state.json.x1.tmp", ".state.json..tmp", "state.json.5.tmp",
		".state.json.88.tmp.keep", "notes.txt"}
	for _, name := range append(append([]string{}, stale...), foreign...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, ".state.json.9.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign = append(foreign, ".state.json.9.tmp")
	busy := filepath.Join(dir, ".state.json.31.tmp")
	if err := os.WriteFile(busy, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	inflight.Store(busy, true)
	foreign = append(foreign, ".state.json.31.tmp")
	if err := WriteKeep(path, []byte(`{"limit":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inflight.Delete(busy)
	want := append([]string{"state.json", "state.json.bak"}, foreign...)
	slices.Sort(want)
	if got := entries(t, dir); !slices.Equal(got, want) {
		t.Fatalf("left in the directory:\n%v\nwant\n%v", got, want)
	}
}

// SweepOld removes an old writer's temporary files from before the start,
// by their exact names in their own directory, one log line each; not a
// link or a directory by such a name, not one changed since the start, not
// another name or another directory's.
func TestSweepOldRemovesOnlyTheOldWritersLeftovers(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	start := time.Now()
	before := start.Add(-time.Hour)
	write := func(dir, name string, at time.Time) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("key"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	stale := []string{".vpn-123456", ".vpn-7", "state.json.tmp", "assist-0123456789ab.bin.tmp"}
	for _, name := range stale {
		write(dir, name, before)
	}
	foreign := []string{".vpn-", ".vpn-12a", ".vpn-123456.tmp", "vpn-123456", ".vpn.json.123.tmp", "state.json",
		"state.json.tmp.1", "assist-0123456789AB.bin.tmp", "assist-0123456789a.bin.tmp"}
	for _, name := range foreign {
		write(dir, name, before)
	}
	write(dir, ".vpn-99", start.Add(time.Hour))
	write(other, ".vpn-123456", before)
	if err := os.Mkdir(filepath.Join(dir, ".vpn-5"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(other, ".vpn-123456")
	if err := os.Symlink(target, filepath.Join(dir, ".vpn-6")); err != nil {
		t.Fatal(err)
	}
	foreign = append(foreign, ".vpn-99", ".vpn-5", ".vpn-6")
	var logged []string
	SweepOld(start, func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) },
		Old{Dir: dir, Name: ".vpn-*"}, Old{Dir: dir, Name: "state.json.tmp"},
		Old{Dir: dir, Name: "assist-????????????.bin.tmp"}, Old{Dir: filepath.Join(dir, "missing"), Name: "x"})
	want := slices.Clone(foreign)
	slices.Sort(want)
	if got := entries(t, dir); !slices.Equal(got, want) {
		t.Fatalf("left in the directory:\n%v\nwant\n%v", got, want)
	}
	if _, err := os.Lstat(target); err != nil {
		t.Fatalf("the other directory's file: %v", err)
	}
	if len(logged) != len(stale) {
		t.Fatalf("logged %q, want a line for each of %v", logged, stale)
	}
	for _, l := range logged {
		if strings.Contains(l, "key") || !strings.Contains(l, dir) {
			t.Fatalf("log line %q: want the path and nothing of the content", l)
		}
	}
}

// syncWatcher calls look as the temporary file is synced.
type syncWatcher struct {
	*os.File
	look func(string)
}

func (w syncWatcher) Sync() error {
	w.look("file")
	return w.File.Sync()
}

// Write and WriteKeep sync each temporary file before it is renamed into
// place, and the directory once the renames are done: a power cut leaves
// the old content or the new, whole.
func TestWriteSyncsBeforeTheRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	var seen []string
	look := func(what string) {
		raw, _ := os.ReadFile(path)
		kept, _ := os.ReadFile(path + Bak)
		seen = append(seen, what+" "+string(raw)+" "+string(kept))
	}
	savedTemp, savedSync := createTemp, syncPath
	createTemp = func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		return syncWatcher{File: f, look: look}, nil
	}
	syncPath = func(p string) error {
		if p != dir {
			t.Errorf("synced %s", p)
		}
		look("dir")
		return savedSync(p)
	}
	t.Cleanup(func() { createTemp, syncPath = savedTemp, savedSync })
	if err := Write(path, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteKeep(path, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []string{"file  ", "dir 1 ", "file 1 ", "file 2 ", "dir 2 2"}
	if !slices.Equal(seen, want) {
		t.Fatalf("each sync, with what the file and its copy held then:\n%q\nwant\n%q", seen, want)
	}
}

// SyncTree syncs every file and directory under the one it is given.
func TestSyncTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app.new")
	for _, name := range []string{"manifest.json", "lib/a.js", "lib/deep/b.js", "META-INF/SIG"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var synced []string
	saved := syncPath
	syncPath = func(path string) error {
		rel, _ := filepath.Rel(dir, path)
		synced = append(synced, filepath.ToSlash(rel))
		return saved(path)
	}
	t.Cleanup(func() { syncPath = saved })
	if err := SyncTree(dir); err != nil {
		t.Fatal(err)
	}
	slices.Sort(synced)
	want := []string{".", "META-INF", "META-INF/SIG", "lib", "lib/a.js", "lib/deep", "lib/deep/b.js", "manifest.json"}
	if !slices.Equal(synced, want) {
		t.Fatalf("synced %v, want %v", synced, want)
	}
	syncPath = func(path string) error {
		if strings.HasSuffix(path, "b.js") {
			return syscall.EIO
		}
		return nil
	}
	if err := SyncTree(dir); !errors.Is(err, syscall.EIO) {
		t.Fatalf("a file that does not sync: %v", err)
	}
}

// WatchSyncs hears of every sync before it starts, on the goroutine that
// makes it: a write's by the file it replaces, the others' by the file
// or directory synced; nil stops it.
func TestWatchSyncs(t *testing.T) {
	dir := t.TempDir()
	path, tree := filepath.Join(dir, "state.json"), filepath.Join(dir, "app.new")
	if err := os.MkdirAll(filepath.Join(tree, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "lib", "a.js"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := func(p string) string { r, _ := filepath.Rel(dir, p); return filepath.ToSlash(r) }
	var seen []string
	savedTemp, savedSync := createTemp, syncPath
	createTemp = func(dir, pattern string) (tempFile, error) {
		f, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return nil, err
		}
		return syncWatcher{File: f, look: func(string) { seen = append(seen, "synced temp") }}, nil
	}
	syncPath = func(p string) error {
		seen = append(seen, "synced "+rel(p))
		return savedSync(p)
	}
	t.Cleanup(func() { createTemp, syncPath = savedTemp, savedSync; WatchSyncs(nil) })
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mine := syscall.Gettid()
	WatchSyncs(func(p string) {
		on := "here"
		if syscall.Gettid() != mine {
			on = "elsewhere"
		}
		seen = append(seen, "heard "+rel(p)+" "+on)
	})
	steps := []struct {
		name string
		do   func() error
		want []string
	}{
		{"Write", func() error { return Write(path, []byte("1"), 0o600) },
			[]string{"heard state.json here", "synced temp", "heard . here", "synced ."}},
		{"WriteKeep", func() error { return WriteKeep(path, []byte("2"), 0o600) },
			[]string{"heard state.json here", "synced temp", "heard state.json.bak here", "synced temp", "heard . here", "synced ."}},
		{"SyncDir", func() error { SyncDir(dir); return nil }, []string{"heard . here", "synced ."}},
		{"SyncFile", func() error { return SyncFile(path) }, []string{"heard state.json here", "synced state.json"}},
		{"SyncTree", func() error { return SyncTree(tree) },
			[]string{"heard app.new here", "synced app.new", "heard app.new/lib here", "synced app.new/lib", "heard app.new/lib/a.js here", "synced app.new/lib/a.js"}},
		{"another goroutine", func() error {
			done := make(chan error)
			go func() { done <- Write(path, []byte("3"), 0o600) }()
			return <-done
		}, []string{"heard state.json elsewhere", "synced temp", "heard . elsewhere", "synced ."}},
	}
	for _, s := range steps {
		seen = nil
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if !slices.Equal(seen, s.want) {
			t.Errorf("%s:\n%q\nwant\n%q", s.name, seen, s.want)
		}
	}
	WatchSyncs(nil)
	seen = nil
	if err := Write(path, []byte("4"), 0o600); err != nil {
		t.Fatal(err)
	}
	if want := []string{"synced temp", "synced ."}; !slices.Equal(seen, want) {
		t.Errorf("after WatchSyncs(nil): %q", seen)
	}
}

// A damaged file reads from its copy and is written whole again; without a
// copy, or with both damaged, nothing is decoded and the files stay.
func TestReadJSONFallsBackOnTheCopy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := WriteKeep(path, []byte(`{"limit":30,"name":"kept"}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"limit":30,"na`), 0o640); err != nil {
		t.Fatal(err)
	}
	if st, bak := readState(t, path); st != (state{30, "kept"}) || !bak {
		t.Fatalf("truncated: %+v (from the copy %v)", st, bak)
	}
	if st, bak := readState(t, path); st != (state{30, "kept"}) || bak {
		t.Fatalf("not written again: %+v (from the copy %v)", st, bak)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
		t.Fatalf("written again with mode %v", st.Mode())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if st, bak := readState(t, path); st != (state{30, "kept"}) || !bak {
		t.Fatalf("missing beside its copy: %+v (from the copy %v)", st, bak)
	}
	for name, files := range map[string][2]string{
		"both damaged":       {`{"limit":`, `[1,`},
		"no copy":            {``, "-"},
		"missing, copy torn": {"-", `{"li`},
		"wrong type":         {`{"limit":"30"}`, "-"},
	} {
		_ = Remove(path)
		for i, p := range []string{path, path + Bak} {
			if files[i] != "-" {
				if err := os.WriteFile(p, []byte(files[i]), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		st := state{Limit: 15, Name: "default"}
		if bak, err := ReadJSON(path, &st); !errors.Is(err, ErrDamaged) || bak || st != (state{15, "default"}) {
			t.Errorf("%s: %+v, %v, from the copy %v", name, st, err, bak)
		}
		if files[0] != "-" {
			if raw, _ := os.ReadFile(path); string(raw) != files[0] {
				t.Errorf("%s: the damaged file is now %q", name, raw)
			}
		}
	}
	_ = Remove(path)
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left after Remove: %v", got)
	}
	st := state{Limit: 15}
	if _, err := ReadJSON(path, &st); !errors.Is(err, fs.ErrNotExist) || st.Limit != 15 {
		t.Fatalf("none: %+v, %v", st, err)
	}
}

// Read falls back on the copy as ReadJSON does, for content its check
// accepts; a file that could not be read is told from one that is torn.
func TestReadFallsBackOnTheCopy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "push.key")
	whole := func(raw []byte) error {
		if len(raw) != 8 {
			return errors.New("not 8 bytes")
		}
		return nil
	}
	if err := WriteKeep(path, []byte("12345678"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("1234"), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, bak, err := Read(path, whole); string(raw) != "12345678" || !bak || err != nil {
		t.Fatalf("torn: %q, from the copy %v, %v", raw, bak, err)
	}
	if raw, bak, err := Read(path, whole); string(raw) != "12345678" || bak || err != nil {
		t.Fatalf("not written again: %q, from the copy %v, %v", raw, bak, err)
	}
	if raw, bak, err := Read(path, nil); string(raw) != "12345678" || bak || err != nil {
		t.Fatalf("without a check: %q, from the copy %v, %v", raw, bak, err)
	}
	var pe *fs.PathError
	if err := os.WriteFile(path+Bak, []byte("123"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("1234"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Read(path, whole); !errors.Is(err, ErrDamaged) || errors.As(err, &pe) {
		t.Fatalf("both torn: %v", err)
	}
	_ = Remove(path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Read(path, whole); !errors.Is(err, ErrDamaged) || !errors.As(err, &pe) {
		t.Fatalf("unreadable: %v", err)
	}
}

// fakeCrypt has DirCrypt take dir, and what is under it, as c until t ends.
func fakeCrypt(t *testing.T, dir string, c Crypt) {
	FakeCrypt(func(d string) Crypt {
		if d == dir || strings.HasPrefix(d, dir+string(filepath.Separator)) {
			return c
		}
		return Plain
	})
	t.Cleanup(func() { FakeCrypt(nil) })
}

// A locked directory (43-phone-partitions.md §11.3): a file looked up there
// by its name is not found (ENOENT), one opened is refused (ENOKEY), no
// file is made (ENOKEY). Each is ErrLocked, never missing or damaged: the
// value keeps what it had, the copy is not read back over the file, and
// nothing is written or removed.
func TestLockedIsNeitherMissingNorDamaged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shell", "state.json")
	if err := WriteKeep(path, []byte(`{"limit":30,"name":"kept"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeCrypt(t, filepath.Join(dir, "shell"), Locked)
	n := Writes()
	notLocked := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrLocked) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrDamaged) {
			t.Errorf("%s: %v, want ErrLocked alone", what, err)
		}
	}

	saved := readFile
	readFile = func(p string) ([]byte, error) {
		if p == path {
			return nil, &fs.PathError{Op: "open", Path: p, Err: syscall.ENOKEY}
		}
		return saved(p)
	}
	st := state{Limit: 15, Name: "default"}
	bak, err := ReadJSON(path, &st)
	notLocked("ENOKEY", err)
	if bak || st != (state{15, "default"}) {
		t.Errorf("ENOKEY: %+v, from the copy %v", st, bak)
	}
	readFile = saved

	for _, p := range []string{path, path + Bak} {
		if err := os.Rename(p, p+".hidden"); err != nil {
			t.Fatal(err)
		}
	}
	bak, err = ReadJSON(path, &st)
	notLocked("not found by its name", err)
	if bak || st != (state{15, "default"}) {
		t.Errorf("not found by its name: %+v, from the copy %v", st, bak)
	}
	_, _, err = Read(filepath.Join(dir, "shell", "sub", "other.key"), nil)
	notLocked("under a directory not found by its name", err)
	notLocked("Remove", Remove(path))

	saved2 := createTemp
	createTemp = func(string, string) (tempFile, error) {
		return nil, &fs.PathError{Op: "open", Path: dir, Err: syscall.ENOKEY}
	}
	notLocked("Write", Write(path, []byte(`{}`), 0o600))
	notLocked("WriteKeep", WriteKeep(path, []byte(`{}`), 0o600))
	createTemp = saved2
	if got := Writes() - n; got != 2 {
		t.Errorf("%d writes begun, want Write's and WriteKeep's first", got)
	}
	for _, p := range []string{path, path + Bak} {
		if _, err := os.Stat(p + ".hidden"); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if got := entries(t, filepath.Join(dir, "shell")); len(got) != 2 {
		t.Errorf("left in the locked directory: %v", got)
	}
}

// Missing stays missing where the directory is not encrypted, or is and
// its key is in the kernel.
func TestMissingInAnOpenDirectory(t *testing.T) {
	for _, c := range []Crypt{Plain, Open} {
		dir := t.TempDir()
		fakeCrypt(t, dir, c)
		path := filepath.Join(dir, "state.json")
		st := state{Limit: 15}
		if _, err := ReadJSON(path, &st); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrLocked) || st.Limit != 15 {
			t.Errorf("%v: %+v, %v", c, st, err)
		}
		if err := Remove(path); err != nil {
			t.Errorf("%v: Remove: %v", c, err)
		}
	}
}

// On a disk without encryption (a computer's, a phone's whose board does
// not set crypt) every directory is plain, also one that is not there.
func TestKernelCryptWithoutEncryption(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{dir, filepath.Join(dir, "a", "b"), "/"} {
		if c := kernelCrypt(d); c != Plain {
			t.Errorf("%s: %v", d, c)
		}
	}
	if c := DirCrypt(dir); c != Plain {
		t.Errorf("DirCrypt: %v", c)
	}
}
