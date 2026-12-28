package shell

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kario-os/kario/devctl"
)

// devSaved is a saved screenshot's or bug report's file, from the reply's
// text; it must be kind-<time>.ext in the developer directory.
func devSaved(t *testing.T, c *Core, req devctl.Request, ext string) []byte {
	t.Helper()
	var out, notes bytes.Buffer
	if err := devctl.Call(c.DevLinkPath(), req, nil, &out, &notes); err != nil {
		t.Fatalf("%s -save: %v", req.Op, err)
	}
	m := regexp.MustCompile(`^saved (.+) \((\d+) bytes\)\n$`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("%s -save said %q (notes %q)", req.Op, out.String(), notes.String())
	}
	if dir, name := filepath.Split(m[1]); dir != c.devDir()+"/" || !regexp.MustCompile(`^`+req.Op+`-\d{8}-\d{6}(-\d+)?\`+ext+`$`).MatchString(name) {
		t.Fatalf("%s saved as %s, not %s-<time>%s in %s", req.Op, m[1], req.Op, ext, c.devDir())
	}
	raw, err := os.ReadFile(m[1])
	if err != nil || fmt.Sprint(len(raw)) != m[2] {
		t.Fatalf("%s: %d bytes, %v; the reply said %s", m[1], len(raw), err, m[2])
	}
	if st, _ := os.Stat(m[1]); st.Mode().Perm() != 0o600 {
		t.Errorf("%s: mode %v", m[1], st.Mode().Perm())
	}
	return raw
}

// Report 017 §4.3: on the 6T's bring-up image phone-dev screenshot and
// bugreport refused root at the USB console because developer mode was
// off, and could not be otherwise: the console holds the USB controller,
// so no computer is ever trusted there. On an image with phone-bringup
// root now gets both with developer mode off, the console's terminal
// gets the file's path in place of its bytes (-save), and everything else
// the link does keeps the gate; another user, and an image without
// phone-bringup (the daily image), keep it for both too.
func TestDevConsoleBringup(t *testing.T) {
	if !alone(t) {
		return
	}
	c := loopCore(t, t.TempDir())
	me := uint32(os.Geteuid())
	bringupDir, rootUID = filepath.Join(t.TempDir(), "none"), me
	_, _, err := devFetch(c, devctl.Request{Op: devctl.OpBugreport})
	wantRefused(t, "a bug report on an image without phone-bringup", err, errDevModeOff)
	_, _, err = devFetch(c, devctl.Request{Op: devctl.OpScreenshot})
	wantRefused(t, "a screenshot on an image without phone-bringup", err, errDevModeOff)

	bringupDir, rootUID = t.TempDir(), me+1
	_, _, err = devFetch(c, devctl.Request{Op: devctl.OpBugreport})
	wantRefused(t, "a bug report for a user who is not root", err, errDevModeOff)

	rootUID = me
	raw, note, err := devFetch(c, devctl.Request{Op: devctl.OpBugreport})
	if err != nil || !strings.Contains(note, "private data left out") {
		t.Fatalf("a bug report for root on a bring-up image: %v %q", err, note)
	}
	if _, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err != nil {
		t.Fatalf("the bug report is no zip: %v", err)
	}
	saved := devSaved(t, c, devctl.Request{Op: devctl.OpBugreport, Save: true}, ".zip")
	if _, err := zip.NewReader(bytes.NewReader(saved), int64(len(saved))); err != nil {
		t.Fatalf("the saved bug report is no zip: %v", err)
	}
	_, _, err = devFetch(c, devctl.Request{Op: devctl.OpScreenshot})
	wantRefused(t, "a screenshot for root on a bring-up image without a renderer", err, errDevNoPixels)

	for _, req := range []devctl.Request{
		{Op: devctl.OpInstall, Size: 1},
		{Op: devctl.OpPush, Path: "x", Size: 1},
		{Op: devctl.OpPull, Path: "x"},
		{Op: devctl.OpKey, Keys: []string{"enter"}},
		{Op: devctl.OpType, Text: "x"},
		{Op: devctl.OpSyslog},
		{Op: devctl.OpForward, Port: 8080},
		{Op: devctl.OpReboot},
		{Op: devctl.OpUpdate, Size: 1},
		{Op: devctl.OpLogs, App: "com.test.sys"},
	} {
		var body io.Reader
		if req.Size > 0 {
			body = strings.NewReader("x")
		}
		err := devctl.Call(c.DevLinkPath(), req, body, io.Discard, nil)
		wantRefused(t, req.Op+" for root on a bring-up image", err, errDevModeOff)
	}

	dir := t.TempDir()
	renderer := filepath.Join(dir, "renderer")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run='^TestFakeSnapRenderer$' -- \"$@\"\n", os.Args[0])
	if err := os.WriteFile(renderer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PHONE_FAKE_FRAMES", filepath.Join(dir, "frames"))
	dev, _ := DeviceByID("bar-t9")
	if err := c.onLoop(func() error { _, err := StartGUI(c, renderer, dev); return err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.onLoop(func() error { c.gui.Close(); return nil }) })
	shot, _, err := devFetch(c, devctl.Request{Op: devctl.OpScreenshot})
	if err != nil {
		t.Fatalf("a screenshot for root on a bring-up image: %v", err)
	}
	if _, err := png.DecodeConfig(bytes.NewReader(shot)); err != nil {
		t.Fatalf("the screenshot is no PNG: %v", err)
	}
	first := devSaved(t, c, devctl.Request{Op: devctl.OpScreenshot, Save: true}, ".png")
	second := devSaved(t, c, devctl.Request{Op: devctl.OpScreenshot, Save: true}, ".png")
	for _, raw := range [][]byte{first, second} {
		if _, err := png.DecodeConfig(bytes.NewReader(raw)); err != nil {
			t.Fatalf("the saved screenshot is no PNG: %v", err)
		}
	}
	if n, _ := filepath.Glob(filepath.Join(c.devDir(), "screenshot-*.png")); len(n) != 2 {
		t.Fatalf("two screenshots saved, %d files: %v", len(n), n)
	}
}
