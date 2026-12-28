package ucm

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/subproc/subproctest"
)

// fakeArecord is an arecord that runs script after writing its arguments
// as a line of the file it returns.
func fakeArecord(t *testing.T, script string) (bin, runs string) {
	t.Helper()
	dir := t.TempDir()
	bin, runs = filepath.Join(dir, "arecord"), filepath.Join(dir, "runs")
	body := "#!/bin/sh\ntrap 'echo stop >> " + runs + "; exit 0' TERM\necho \"$*\" >> " + runs + "\n" + script
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, runs
}

// linesOf waits up to 5 s for the file to have n lines.
func linesOf(t *testing.T, path string, n int) []string {
	t.Helper()
	var got []string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(path)
		if got = strings.Split(strings.TrimSpace(string(raw)), "\n"); len(raw) == 0 {
			got = nil
		}
		if len(got) >= n {
			break
		}
	}
	return got
}

// Arecord records from the PCM held, the same again changing nothing,
// until another is held or none; it has ended the arecord it stops when
// Hold returns.
func TestArecord(t *testing.T) {
	bin, runs := fakeArecord(t, "while :; do sleep 0.05; done\n")
	a := &Arecord{Path: bin, Log: func(l string) { t.Errorf("logged %q", l) }}
	const one, five = "-q -D plughw:O6T,1 -t raw -f S16_LE -c 1 -r 16000 /dev/null", "-q -D plughw:O6T,5 -t raw -f S16_LE -c 1 -r 16000 /dev/null"
	a.Hold("plughw:O6T,1")
	a.Hold("plughw:O6T,1")
	if got := linesOf(t, runs, 1); !slices.Equal(got, []string{one}) {
		t.Fatalf("held: %q", got)
	}
	a.Hold("plughw:O6T,5")
	if got := linesOf(t, runs, 3); !slices.Equal(got, []string{one, "stop", five}) {
		t.Fatalf("another: %q", got)
	}
	a.Hold("")
	raw, _ := os.ReadFile(runs)
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); !slices.Equal(got, []string{one, "stop", five, "stop"}) {
		t.Fatalf("let go: %q", got)
	}
}

// An arecord that fails (the PCM busy) runs again every Retry while its
// PCM is held, and no more once it is let go; the log has the reason
// once, without arecord's name and source line.
func TestArecordRetries(t *testing.T) {
	bin, runs := fakeArecord(t, "echo 'arecord: main:831: audio open error: Device or resource busy' >&2\nexit 1\n")
	var mu sync.Mutex
	var said []string
	a := &Arecord{Path: bin, Retry: 20 * time.Millisecond, Log: func(l string) {
		mu.Lock()
		defer mu.Unlock()
		said = append(said, l)
	}}
	a.Hold("plughw:O6T,1")
	if got := linesOf(t, runs, 3); len(got) < 3 {
		t.Fatalf("ran %q", got)
	}
	a.Hold("")
	n := len(linesOf(t, runs, 0))
	time.Sleep(100 * time.Millisecond)
	if got := linesOf(t, runs, 0); len(got) != n {
		t.Fatalf("ran %d times after it was let go", len(got)-n)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"call microphone plughw:O6T,1: audio open error: Device or resource busy (again in 20ms)"}; !slices.Equal(said, want) {
		t.Fatalf("logged %q, want %q", said, want)
	}
}

// arecord ends with audiod however audiod ends: one left over would hold
// the PCM, and the next audiod's arecord would find it busy.
func TestArecordDiesWithAudiod(t *testing.T) {
	if subproctest.Child(t) {
		(&Arecord{}).Hold("plughw:O6T,1")
		time.Sleep(time.Minute)
		t.Fatal("not killed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "arecord"), []byte(subproctest.StandIn), 0o755); err != nil {
		t.Fatal(err)
	}
	if pid := subproctest.Survivor(t, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")); pid != 0 {
		t.Fatalf("arecord (pid %d) outlived audiod", pid)
	}
}
