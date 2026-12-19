// Package sdwatchtest stands in for systemd watching a service
// (WatchdogSec=), for tests that the service pets its watchdog only while
// its requests or its engine loop pass (sdwatch.Watch), and that its Main
// does.
package sdwatchtest

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/sdwatch"
)

// Beat is the beat of the watches under the stand-in: its timeout is four.
const Beat = 10 * time.Millisecond

var usec = strconv.FormatInt((4 * Beat).Microseconds(), 10)

// Pets is systemd's end of $NOTIFY_SOCKET.
type Pets struct {
	conn *net.UnixConn
	addr string
}

func listen(t testing.TB) *Pets {
	t.Helper()
	addr := filepath.Join(t.TempDir(), "notify")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &Pets{conn: conn, addr: addr}
}

// Systemd stands in for systemd watching the test's own process until the
// test's end.
func Systemd(t *testing.T) *Pets {
	t.Helper()
	p := listen(t)
	t.Setenv("NOTIFY_SOCKET", p.addr)
	t.Setenv("WATCHDOG_USEC", usec)
	t.Setenv("WATCHDOG_PID", strconv.Itoa(os.Getpid()))
	return p
}

// Next waits up to d for a pet and says whether one came; anything else
// sent fails t.
func (p *Pets) Next(t testing.TB, d time.Duration) bool {
	t.Helper()
	got := p.Message(t, d)
	if got != "" && got != "WATCHDOG=1" {
		t.Fatalf("systemd got %q, not a pet", got)
	}
	return got != ""
}

// Message waits up to d for what the service sends systemd and returns
// it, "" when nothing came.
func (p *Pets) Message(t testing.TB, d time.Duration) string {
	t.Helper()
	buf := make([]byte, 256)
	p.conn.SetReadDeadline(time.Now().Add(d))
	n, err := p.conn.Read(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(buf[:n])
}

// HeldUp watches with probe as the service does, under the stand-in, and
// checks the pets: one at once, none for 15 beats once hold has held the
// service up (it returns when it has), one again after release. A check
// that fails releases the service too: the test's cleanups may wait for it.
func HeldUp(t *testing.T, probe func(), hold, release func()) {
	t.Helper()
	pets := Systemd(t)
	stop := sdwatch.Watch(probe)
	defer stop()
	if !pets.Next(t, 10*time.Second) {
		t.Fatal("no pet as the watch started")
	}
	hold()
	release = sync.OnceFunc(release)
	defer release()
	for i := 0; i < 3 && pets.Next(t, 5*Beat); i++ {
	}
	if pets.Next(t, 15*Beat) {
		t.Fatal("petted while the service was held up")
	}
	release()
	if !pets.Next(t, 10*time.Second) {
		t.Fatal("no pet once the service was let go")
	}
}

// asMain marks a test binary MainPets runs as the program.
const asMain = "KARIO_SDWATCHTEST_MAIN"

// AsMain runs main and exits when MainPets started this test binary as the
// program; else it returns at once. TestMain calls it first.
func AsMain(main func()) {
	if os.Getenv(asMain) != "1" {
		return
	}
	main()
	os.Exit(0)
}

// MainPets runs this test binary as the program (AsMain in its TestMain)
// with args, watched by the stand-in, and fails t unless it pets the
// watchdog within a minute. The program is killed at the test's end.
func MainPets(t *testing.T, args ...string) {
	t.Helper()
	pets := listen(t)
	cmd := exec.Command(os.Args[0], args...)
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "NOTIFY_SOCKET" && !strings.HasPrefix(k, "WATCHDOG_") && k != asMain {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	// No WATCHDOG_PID: the pid is not known before the start.
	cmd.Env = append(cmd.Env, asMain+"=1", "NOTIFY_SOCKET="+pets.addr, "WATCHDOG_USEC="+usec)
	var out output
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var ended error
	done := make(chan struct{})
	go func() { ended = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-done
	})
	for end := time.Now().Add(time.Minute); time.Now().Before(end); {
		if pets.Next(t, 100*time.Millisecond) {
			return
		}
		select {
		case <-done:
			t.Fatalf("the program ended (%v) without a pet; its output:\n%s", ended, out.String())
		default:
		}
	}
	t.Fatalf("the program did not pet the watchdog in a minute; its output:\n%s", out.String())
}

// output is the program's: exec copies it in from goroutines of its own.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}
