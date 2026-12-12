package devcmd

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/devctl"
)

// shellSays is a Shell's socket in a run directory of its own (phone-dev
// finds it through devctl.RunDirEnv) that answers each request with
// answer and hands it to the test.
func shellSays(t *testing.T, answer devctl.Reply) <-chan devctl.Request {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(devctl.RunDirEnv, dir)
	ln, err := net.Listen("unix", filepath.Join(dir, devctl.Sock))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	asked := make(chan devctl.Request, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			req, err := devctl.ReadRequest(bufio.NewReader(conn))
			if err == nil {
				asked <- req
				_ = devctl.WriteReply(conn, answer)
			}
			conn.Close()
		}
	}()
	return asked
}

// pty is the terminal end of a new pseudo-terminal, as the bring-up
// image's USB console is a terminal.
func pty(t *testing.T) *os.File {
	t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	t.Cleanup(func() { ptmx.Close() })
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	n, err := unix.IoctlGetUint32(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	f, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// A screenshot or a bug report asked with -save, or onto a terminal, stays
// on the phone (the Shell says where); onto anything else its bytes come
// out as before, so kario device's pipe still gets them.
func TestSave(t *testing.T) {
	asked := shellSays(t, devctl.Reply{OK: true, Text: "saved /var/lib/phone/dev/x"})
	var out, notes bytes.Buffer
	for _, tc := range []struct {
		args []string
		save bool
	}{
		{[]string{"screenshot"}, false},
		{[]string{"bugreport"}, false},
		{[]string{"screenshot", "-save"}, true},
		{[]string{"bugreport", "-save"}, true},
	} {
		if err := Run(tc.args, nil, &out, &notes); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if req := <-asked; req.Save != tc.save {
			t.Errorf("%v: save %v, want %v", tc.args, req.Save, tc.save)
		}
	}
	for _, args := range [][]string{{"screenshot", "-o"}, {"bugreport", "-save", "x"}} {
		if err := Run(args, nil, &out, &notes); err == nil {
			t.Errorf("%v: no usage error", args)
		}
	}
	term := pty(t)
	if err := Run([]string{"screenshot"}, nil, term, &notes); err != nil {
		t.Fatal(err)
	}
	if req := <-asked; !req.Save {
		t.Error("a screenshot onto a terminal was not saved on the phone")
	}
	if r, w, err := os.Pipe(); err == nil {
		defer r.Close()
		defer w.Close()
		if terminal(w) {
			t.Error("a pipe counts as a terminal")
		}
	}
}

// standby-report asks for the last night (devctl.StandbyHours) or -hours;
// its text comes on standard output, the zip the phone kept beside it.
func TestStandbyReport(t *testing.T) {
	asked := shellSays(t, devctl.Reply{OK: true, Size: 0, Note: "saved /var/lib/phone/dev/standby-20261205-070000.zip (5120 bytes)"})
	var out, notes bytes.Buffer
	for _, tc := range []struct {
		args  []string
		hours int
	}{
		{[]string{"standby-report"}, devctl.StandbyHours},
		{[]string{"standby-report", "-hours", "8"}, 8},
		{[]string{"standby-report", "-hours=168"}, 168},
	} {
		notes.Reset()
		if err := Run(tc.args, nil, &out, &notes); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if req := <-asked; req.Op != devctl.OpStandbyReport || req.Hours != tc.hours {
			t.Errorf("%v: asked %+v, want %d hours", tc.args, req, tc.hours)
		}
		if notes.String() != "saved /var/lib/phone/dev/standby-20261205-070000.zip (5120 bytes)\n" {
			t.Errorf("%v: notes %q", tc.args, notes.String())
		}
	}
	for _, args := range [][]string{{"standby-report", "-hours", "0"}, {"standby-report", "-hours", "169"}, {"standby-report", "8"}, {"standby-report", "-save"}} {
		if err := Run(args, nil, &out, &notes); err == nil {
			t.Errorf("%v: no usage error", args)
		}
	}
}
