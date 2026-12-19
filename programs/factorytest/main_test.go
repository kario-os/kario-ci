package factorytest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/factory"
)

const (
	qemuSKU = "../../factory/testdata/qemu-t9.json"
	flipSKU = "../../factory/testdata/ref-flip-qcm6490-4g.json"
)

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ftp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func report(t *testing.T, out []byte) factory.Report {
	t.Helper()
	var r factory.Report
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("stdout is not a report: %v\n%s", err, out)
	}
	return r
}

// On the phone (here a made-up one): the report on stdout and in the file.
func TestLocalRun(t *testing.T) {
	dir := shortDir(t)
	out := filepath.Join(dir, "report.json")
	var stdout bytes.Buffer
	code := run([]string{"--fake", filepath.Join(dir, "unit"), "--run-dir", filepath.Join(dir, "run"), "--sku", qemuSKU, "--auto", "--out", out}, &stdout)
	if code != factory.ExitPass {
		t.Fatalf("auto on a whole unit: exit %d\n%s", code, stdout.String())
	}
	r := report(t, stdout.Bytes())
	if r.Mode != factory.ModeAuto || r.SKU != "qemu-t9" || r.DeviceID == "" {
		t.Errorf("report %+v", r)
	}
	if raw, err := os.ReadFile(out); err != nil || report(t, raw).DeviceID != r.DeviceID {
		t.Errorf("report file: %v", err)
	}
	stdout.Reset()
	code = run([]string{"--fake", filepath.Join(dir, "unit"), "--run-dir", filepath.Join(dir, "run"), "--sku", qemuSKU, "--out", out}, &stdout)
	if code != factory.ExitFail {
		t.Errorf("full test with no factory screen: exit %d", code)
	}
	if code := run([]string{"--no-such-flag"}, &stdout); code != factory.ExitError {
		t.Errorf("usage: exit %d", code)
	}
	if code := run([]string{"--sku", filepath.Join(dir, "none.json"), "--auto"}, &stdout); code != factory.ExitError {
		t.Errorf("no SKU: exit %d", code)
	}
}

// The station's command line against a unit's runner: the exit code
// follows the unit's hardware, its identity and its keystore.
func TestStation(t *testing.T) {
	sku, err := factory.LoadSKU(qemuSKU)
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDir(t)
	f, err := factory.NewFake(filepath.Join(dir, "unit"), sku, factory.FakeOptions{Keystore: true})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ts := httptest.NewServer(factory.NewServer(f.Env, sku, "").Station())
	defer ts.Close()
	id, _, _ := f.Store.CSR()
	out := filepath.Join(dir, "r.json")
	station := func(extra ...string) (int, string) {
		var stdout bytes.Buffer
		code := run(append([]string{"--unit", ts.URL, "--out", out}, extra...), &stdout)
		return code, stdout.String()
	}

	if code, s := station("--auto", "--device", id); code != factory.ExitPass {
		t.Fatalf("whole unit: exit %d\n%s", code, s)
	}
	if code, _ := station("--auto", "--device", "someone-else"); code != factory.ExitError {
		t.Errorf("another unit's DEVICE_ID: exit %d", code)
	}
	if err := f.Remove("wifi"); err != nil {
		t.Fatal(err)
	}
	code, s := station("--auto")
	if code != factory.ExitFail {
		t.Fatalf("no Wi-Fi: exit %d", code)
	}
	if r := report(t, []byte(s)); r.Checks == nil {
		t.Fatal("no checks")
	} else if c, _ := r.Result("wifi"); c.Result != factory.Fail {
		t.Errorf("no Wi-Fi: %+v", c)
	}

	var stdout bytes.Buffer
	if code := run([]string{"--unit", ts.URL, "--provision", filepath.Join(dir, "ca")}, &stdout); code != factory.ExitPass {
		t.Fatalf("provision: exit %d", code)
	}
	if !f.Store.Provisioned() {
		t.Fatal("the keystore is not provisioned")
	}
	if code, s := station("--auto"); code != factory.ExitRefused || report(t, []byte(s)).Refused == "" {
		t.Errorf("provisioned: exit %d\n%s", code, s)
	}
	if code := run([]string{"--unit", ts.URL, "--provision", filepath.Join(dir, "ca")}, &stdout); code != factory.ExitRefused {
		t.Errorf("provisioned again: exit %d", code)
	}
	if code := run([]string{"--unit", "127.0.0.1:1", "--auto"}, &stdout); code != factory.ExitError {
		t.Errorf("no unit: exit %d", code)
	}
}

func TestGateCommand(t *testing.T) {
	dir := shortDir(t)
	mark := filepath.Join(dir, "factory", "on")
	var stdout bytes.Buffer
	if code := run([]string{"--fake", filepath.Join(dir, "unit"), "--sku", qemuSKU, "--gate", "--mark", mark}, &stdout); code != factory.ExitPass || !factory.Active(mark) {
		t.Fatalf("unprovisioned: exit %d, mark %v", code, factory.Active(mark))
	}
	if code := run([]string{"--sku", qemuSKU, "--run-dir", filepath.Join(dir, "none"), "--gate", "--mark", mark}, &stdout); code != factory.ExitRefused || factory.Active(mark) {
		t.Fatalf("no keystore: exit %d, mark %v", code, factory.Active(mark))
	}
}

// fakeLid is the stand-in lid's device as the tests see it.
type fakeLid struct {
	mu     sync.Mutex
	made   []string
	closed int
}

func (l *fakeLid) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed++
	return nil
}

func (l *fakeLid) state() ([]string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.made...), l.closed
}

// fakeLidKernel replaces the kernel: make fails with makeErr, and the
// device made is listed after listAfter calls of nodes (never if < 0).
func fakeLidKernel(t *testing.T, makeErr error, listAfter int) *fakeLid {
	t.Helper()
	l := &fakeLid{}
	saved, savedWait := lidKernel, lidWait
	t.Cleanup(func() { lidKernel, lidWait = saved, savedWait })
	lidWait = 200 * time.Millisecond
	calls := 0
	lidKernel.make = func(name string) (io.Closer, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if makeErr != nil {
			return nil, makeErr
		}
		l.made = append(l.made, name)
		return l, nil
	}
	lidKernel.nodes = func(name string) []string {
		l.mu.Lock()
		defer l.mu.Unlock()
		calls++
		if len(l.made) == 0 || listAfter < 0 || calls <= listAfter {
			return nil
		}
		return []string{"/dev/input/event4"}
	}
	return l
}

// emulatorFlip is qemu-flip's sku.json as the test reads it: the
// emulator's with a lid.
func emulatorFlip(t *testing.T) factory.SKU {
	t.Helper()
	sku, err := factory.LoadSKU(qemuSKU)
	if err != nil {
		t.Fatal(err)
	}
	sku.ID, sku.Board, sku.Lid = "qemu-flip", "qemuarm64-flip", "Lid"
	return sku
}

// syncBuffer is stdout written by the stand-in's goroutine.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The emulator's flip: the lid sku.json names is made, said once the
// kernel lists it, kept until the program is stopped, and removed then.
func TestStandInLid(t *testing.T) {
	l := fakeLidKernel(t, nil, 2)
	sku := emulatorFlip(t)
	var stdout syncBuffer
	stop := make(chan os.Signal)
	done := make(chan int)
	go func() { done <- standInLid(&stdout, sku, stop) }()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(stdout.String(), "made"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not said: %q", stdout.String())
		}
	}
	if made, closed := l.state(); len(made) != 1 || made[0] != "Lid" || closed != 0 {
		t.Fatalf("made %v, closed %d before the stop", made, closed)
	}
	if want := "stand-in lid \"Lid\" made (uinput): /dev/input/event4\n"; stdout.String() != want {
		t.Errorf("said %q, want %q", stdout.String(), want)
	}
	select {
	case code := <-done:
		t.Fatalf("ended before the stop: exit %d", code)
	case <-time.After(100 * time.Millisecond):
	}
	stop <- os.Interrupt
	if code := <-done; code != factory.ExitPass {
		t.Errorf("stopped: exit %d", code)
	}
	if _, closed := l.state(); closed != 1 {
		t.Errorf("closed %d times after the stop", closed)
	}
}

// Nothing is made on a phone or on an emulator without a lid, and a lid
// the kernel does not list or uinput refuses fails the stand-in.
func TestStandInLidRefused(t *testing.T) {
	ref, err := factory.LoadSKU(flipSKU)
	if err != nil {
		t.Fatal(err)
	}
	qemu, err := factory.LoadSKU(qemuSKU)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name      string
		sku       factory.SKU
		makeErr   error
		listAfter int
		made      int
	}{
		{"a phone's flip", ref, nil, 0, 0},
		{"the emulator without a lid", qemu, nil, 0, 0},
		{"uinput refuses", emulatorFlip(t), errors.New("permission denied"), 0, 0},
		{"never listed", emulatorFlip(t), nil, -1, 1},
	} {
		l := fakeLidKernel(t, c.makeErr, c.listAfter)
		var stdout bytes.Buffer
		if code := standInLid(&stdout, c.sku, make(chan os.Signal)); code != factory.ExitError || stdout.Len() > 0 {
			t.Errorf("%s: exit %d, said %q", c.name, code, stdout.String())
		}
		if made, closed := l.state(); len(made) != c.made || closed != c.made {
			t.Errorf("%s: made %v, closed %d", c.name, made, closed)
		}
	}
	l := fakeLidKernel(t, nil, 0)
	var stdout bytes.Buffer
	if code := run([]string{"--sku", flipSKU, "--stand-in-lid"}, &stdout); code != factory.ExitError {
		t.Errorf("--stand-in-lid on a phone's SKU: exit %d", code)
	}
	if made, _ := l.state(); len(made) != 0 {
		t.Errorf("--stand-in-lid on a phone's SKU made %v", made)
	}
}
