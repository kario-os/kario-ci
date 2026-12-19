package sdk

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// startZoneChild marks the test binary run again by TestLocalKeepsTheStartZone.
const startZoneChild = "SDK_TEST_START_ZONE_CHILD"

// zoneApp is an app on a socket pair whose other end is returned, running
// until the test ends; zone events it gets go to events.
func zoneApp(t *testing.T, events chan<- string) *os.File {
	t.Setenv("TZ", "UTC")
	t.Cleanup(func() { zone.Store(nil) })
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := os.NewFile(uintptr(fds[1]), "shell")
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	a.OnEvent = func(name, value string) {
		if name == ui.EventTimeZone {
			events <- Now().Location().String() + " " + Zone().String() + " " + os.Getenv("TZ")
		}
	}
	go func() { _ = a.Run() }()
	t.Cleanup(func() { shell.Close() })
	return shell
}

func sendZone(t *testing.T, shell *os.File, name string) {
	t.Helper()
	if _, err := shell.Write([]byte(`{"t":"event","event":"time.zone","value":"` + name + `"}` + "\n")); err != nil {
		t.Fatal(err)
	}
}

// A time zone event puts the zone in force before the app hears of it.
func TestTimeZoneEvent(t *testing.T) {
	local := time.Local
	got := make(chan string, 1)
	shell := zoneApp(t, got)
	sendZone(t, shell, "America/Mexico_City")
	select {
	case z := <-got:
		if z != "America/Mexico_City America/Mexico_City America/Mexico_City" {
			t.Errorf("zone in force when the app heard of it (Now, Zone, TZ): %q", z)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no time zone event")
	}
	if time.Local != local {
		t.Error("the time zone event replaced time.Local")
	}
}

// time.Local stays the zone TZ named at the start in an app that had not
// read it before its first time zone event. Go reads TZ into time.Local once
// per process, the first time it is used, so the app is a fresh process:
// this test binary again.
func TestLocalKeepsTheStartZone(t *testing.T) {
	if os.Getenv(startZoneChild) != "" {
		zoneBeforeLocal(t, "Europe/Madrid")
		return
	}
	for _, z := range []string{"Asia/Shanghai", "Europe/Madrid"} {
		if _, err := time.LoadLocation(z); err != nil {
			t.Skip(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLocalKeepsTheStartZone$", "-test.count=1")
	cmd.Env = append(os.Environ(), startZoneChild+"=1", "TZ=Asia/Shanghai")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_, said, ok := strings.Cut(string(out), "time.Local: ")
	if !ok {
		t.Fatalf("the app said:\n%s", out)
	}
	said, _, _ = strings.Cut(said, "\n")
	if said != "Asia/Shanghai CST 28800" {
		t.Errorf("time.Local and time.Now().Zone() after a time zone event for Europe/Madrid in an app started in Asia/Shanghai: %q", said)
	}
}

// zoneBeforeLocal is the app of TestLocalKeepsTheStartZone: it hears of a
// time zone event for name before anything has read time.Local, then says
// what time.Local and time.Now are in.
func zoneBeforeLocal(t *testing.T, name string) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	shell := os.NewFile(uintptr(fds[1]), "shell")
	defer shell.Close()
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	heard := make(chan struct{})
	a.OnEvent = func(event, value string) {
		if event == ui.EventTimeZone {
			close(heard)
		}
	}
	go func() { _ = a.Run() }()
	sendZone(t, shell, name)
	select {
	case <-heard:
	case <-time.After(5 * time.Second):
		t.Fatal("no time zone event")
	}
	abbr, offset := time.Now().Zone()
	fmt.Printf("time.Local: %s %s %d\n", time.Local, abbr, offset)
}

// The zone changes while another goroutine of the app reads the clock: the
// race detector finds nothing, and a read the reader begins once the app
// has heard of an event is in that event's zone. The reader is asked for
// that read: a busy machine may leave it without a turn for any time.
func TestZoneChangeWhileNowIsRead(t *testing.T) {
	got := make(chan string, 16)
	shell := zoneApp(t, got)
	stop, done, ask := make(chan struct{}), make(chan struct{}), make(chan chan string)
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case reply := <-ask:
				reply <- Now().Location().String()
			default:
				_ = Now().Location().String()
			}
		}
	}()
	defer func() {
		close(stop)
		<-done
	}()
	for _, z := range []string{"America/Mexico_City", "Asia/Shanghai", "Europe/Madrid", "Asia/Shanghai"} {
		sendZone(t, shell, z)
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatalf("no time zone event for %s", z)
		}
		reply := make(chan string)
		ask <- reply
		if read := <-reply; read != z {
			t.Errorf("the reader's clock is in %q after the event for %s", read, z)
		}
	}
}
