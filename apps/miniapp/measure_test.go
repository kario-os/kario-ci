package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/tools/prebuilt"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
	"github.com/ulikunitz/xz"
)

// TestMeasureHost is a host's start to its home screen, the opening of a
// mini-program (notes) to its first page, the first and once its runtime is
// up (goja keeps it, kario-jsrt starts a new one each time), and the
// memory of the host and its runtimes with the program open, each a
// median of runs, for host binaries started as the Shell starts apps:
//
//	KARIO_MEASURE_MINIAPP="before=/path/to/old/miniapp after=$PWD/build/bin/miniapp after+sandbox=$PWD/build/bin/miniapp" \
//	    go test -run MeasureHost -v ./apps/miniapp
//
// A binary runs beside kario-jsrt (make jsrt's); one whose name ends in
// +sandbox beside build/usr's phone-sandbox too (skipped when make build's
// prefix is missing or older than its sources).
//
// With KARIO_MEASURE_MINIAPP_PROGRAMS=n, a binary's runs share a data
// directory where n signed programs are installed, the first carrying 16
// MB of text in xz (KARIO_MEASURE_MINIAPP_TEXT=m: m MB), and the first
// run's start is also given apart (a host that keeps its scans scans them
// then), with when home first lists the first program.
func TestMeasureHost(t *testing.T) {
	spec := os.Getenv("KARIO_MEASURE_MINIAPP")
	if spec == "" {
		t.Skip("KARIO_MEASURE_MINIAPP is not set")
	}
	bin := jsrtBinary(t)
	programs, _ := strconv.Atoi(os.Getenv("KARIO_MEASURE_MINIAPP_PROGRAMS"))
	text, err := strconv.Atoi(os.Getenv("KARIO_MEASURE_MINIAPP_TEXT"))
	if err != nil || text <= 0 {
		text = 16
	}
	var packed []byte
	if programs > 0 {
		packed = xzText(t, text<<20)
	}
	type subject struct{ name, dir string }
	var subjects []subject
	for _, kv := range strings.Fields(spec) {
		name, path, _ := strings.Cut(kv, "=")
		dir := t.TempDir()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "phone-app-miniapp"), raw, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Symlink(bin, filepath.Join(dir, jsrt.Program))
		if strings.HasSuffix(name, "+sandbox") {
			_ = os.Symlink(filepath.Join(prebuilt.Prefix(t), "lib", "phone", "bin", "phone-sandbox"), filepath.Join(dir, "phone-sandbox"))
		}
		subjects = append(subjects, subject{name, dir})
	}
	const runs = 15
	for _, s := range subjects {
		data := ""
		if programs > 0 {
			data = t.TempDir()
			installMeasured(t, data, programs, packed)
		}
		var home, listed, open, reopen []time.Duration
		var hostIdle, hostPss, kidsPss, hostRss, kidsRss []int
		for i := 0; i < runs; i++ {
			dir, first := data, ""
			if dir == "" {
				dir = t.TempDir()
			} else {
				first = "mp.measure.p00"
			}
			r := measureRun(t, filepath.Join(s.dir, "phone-app-miniapp"), dir, first)
			home, listed, open, reopen = append(home, r.home), append(listed, r.listed), append(open, r.open), append(reopen, r.reopen)
			hostIdle, hostPss, kidsPss = append(hostIdle, r.idlePss), append(hostPss, r.hostPss), append(kidsPss, r.kidsPss)
			hostRss, kidsRss = append(hostRss, r.hostRss), append(kidsRss, r.kidsRss)
		}
		t.Logf("%-15s home %5.1f ms (first %5.1f ms, listing the programs %5.1f ms)  open %5.1f ms  reopen %5.1f ms  | idle host Pss %5d KB | open: host Pss %5d KB (Rss %5d), runtimes Pss %5d KB (Rss %5d), total Pss %5d KB",
			s.name, ms(median(home)), ms(home[0]), ms(listed[0]), ms(median(open)), ms(median(reopen)), median(hostIdle),
			median(hostPss), median(hostRss), median(kidsPss), median(kidsRss), median(hostPss)+median(kidsPss))
	}
}

// xzText is n bytes of this package's text, repeated as adscan's
// BenchmarkScan repeats an app's, in xz.
func xzText(t *testing.T, n int) []byte {
	t.Helper()
	var all []byte
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "testdata":
			return filepath.SkipDir
		case d.IsDir() || strings.HasSuffix(p, "_test.go"):
			return nil
		}
		raw, err := os.ReadFile(p)
		if err == nil && utf8.Valid(raw) && bytes.IndexByte(raw, 0) < 0 {
			all = append(all, raw...)
		}
		return err
	})
	if err != nil || len(all) == 0 {
		t.Fatalf("the package's text: %v", err)
	}
	var b bytes.Buffer
	w, err := xz.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	for n > 0 {
		k := min(len(all), n)
		for k > 0 && k < len(all) && !utf8.RuneStart(all[k]) {
			k--
		}
		if k == 0 {
			break
		}
		_, _ = w.Write(all[:k])
		n -= k
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// installMeasured installs n signed programs in data, each the sample
// counter under an ID and a name of its own, the first also carrying
// packed (assets/text.js.xz).
func installMeasured(t *testing.T, data string, n int, packed []byte) {
	t.Helper()
	store, err := pkg.DevStore(filepath.Join(t.TempDir(), "store"), filepath.Join(data, "trust"))
	if err != nil {
		t.Fatal(err)
	}
	dev, err := pkg.DevDeveloper(filepath.Join(t.TempDir(), "developers"), "test", store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "mp"), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := pkg.LoadRoots(filepath.Join(data, "trust"))
	for i := range n {
		src := t.TempDir()
		if err := os.CopyFS(src, os.DirFS(counterDir)); err != nil {
			t.Fatal(err)
		}
		id := fmt.Sprintf("mp.measure.p%02d", i)
		manifest, _ := json.Marshal(map[string]string{"id": id, "version": "1.0"})
		app, _ := json.Marshal(map[string]any{"name": fmt.Sprintf("Measure %d", i), "permissions": []string{"storage"}})
		files := map[string][]byte{"manifest.json": manifest, "app.json": app}
		if i == 0 {
			files["assets/text.js.xz"] = packed
		}
		for name, raw := range files {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(src, name)), 0o755)
			if err := os.WriteFile(filepath.Join(src, name), raw, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := pkg.Build(src, dev)
		if err != nil {
			t.Fatal(err)
		}
		p, err := pkg.Open(raw, roots)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Extract(filepath.Join(data, "mp", id)); err != nil {
			t.Fatal(err)
		}
	}
}

type measured struct {
	home, listed, open, reopen                  time.Duration
	idlePss, hostPss, kidsPss, hostRss, kidsRss int
}

// measureRun is a run of the host exe on data; with first, it waits until
// home lists the program first (listed) before it opens notes.
func measureRun(t *testing.T, exe, data, first string) measured {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	parent, child := os.NewFile(uintptr(fds[0]), "shell"), os.NewFile(uintptr(fds[1]), "app")
	cmd := exec.Command(exe)
	cmd.ExtraFiles = []*os.File{child}
	cmd.Env = []string{"PHONE_UI_FD=3", "PHONE_APP_ID=" + testHostID, "PHONE_DATA_DIR=" + data, "PHONE_LANG=en",
		"HOME=" + data, "PATH=" + os.Getenv("PATH"), "GOMEMLIMIT=144MiB"}
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child.Close()
	conn := wire.New(parent)
	defer func() {
		conn.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	msgs := make(chan ui.Msg, 256)
	go func() {
		for {
			var m ui.Msg
			if conn.Recv(&m) != nil {
				close(msgs)
				return
			}
			msgs <- m
		}
	}()
	next := func(match func(ui.Msg) bool) {
		timeout := time.After(10 * time.Second)
		for {
			select {
			case m, ok := <-msgs:
				if !ok {
					t.Fatal("the host ended")
				}
				if match(m) {
					return
				}
			case <-timeout:
				t.Fatal("timed out")
			}
		}
	}
	var r measured
	next(func(m ui.Msg) bool { return m.T == ui.MsgHello })
	_ = conn.Send(ui.Msg{T: ui.MsgStart})
	var home ui.Screen
	next(func(m ui.Msg) bool {
		if m.T != ui.MsgReset {
			return false
		}
		home = *m.Screen
		return true
	})
	r.home = time.Since(t0)
	r.listed = r.home
	if first != "" && !lists(home, first) {
		next(func(m ui.Msg) bool { return m.Screen != nil && m.Screen.ID == "home" && lists(*m.Screen, first) })
		r.listed = time.Since(t0)
	}
	time.Sleep(300 * time.Millisecond)
	r.idlePss, _ = memory(cmd.Process.Pid)
	var page string
	opened := func(m ui.Msg) bool {
		if m.T == ui.MsgPush && strings.HasPrefix(m.Screen.ID, "mp:notes:index:") {
			page = m.Screen.ID
			return true
		}
		return false
	}
	t1 := time.Now()
	_ = conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: "home", Node: "p:notes", Action: ui.ActionOpen})
	next(opened)
	r.open = time.Since(t1)
	time.Sleep(300 * time.Millisecond)
	r.hostPss, r.hostRss = memory(cmd.Process.Pid)
	for _, pid := range children(cmd.Process.Pid) {
		p, rss := memory(pid)
		r.kidsPss, r.kidsRss = r.kidsPss+p, r.kidsRss+rss
	}
	_ = conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: page, Action: "mp.exit"})
	next(func(m ui.Msg) bool { return m.T == ui.MsgPop })
	_ = conn.Send(ui.Msg{T: ui.MsgPopped, ScreenID: page})
	time.Sleep(100 * time.Millisecond)
	t2 := time.Now()
	_ = conn.Send(ui.Msg{T: ui.MsgAction, ScreenID: "home", Node: "p:notes", Action: ui.ActionOpen})
	next(opened)
	r.reopen = time.Since(t2)
	return r
}

// memory is a process's Pss and Rss in KB.
func memory(pid int) (pss, rss int) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/smaps_rollup", pid))
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		n, _ := strconv.Atoi(fields[1])
		switch fields[0] {
		case "Pss:":
			pss = n
		case "Rss:":
			rss = n
		}
	}
	return pss, rss
}

func children(pid int) []int {
	var out []int
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", n))
		if err != nil {
			continue
		}
		s := string(raw)
		if i := strings.LastIndexByte(s, ')'); i > 0 {
			if f := strings.Fields(s[i+1:]); len(f) > 1 && f[1] == strconv.Itoa(pid) {
				out = append(out, n)
			}
		}
	}
	return out
}

func median[T int | time.Duration](xs []T) T {
	s := slices.Clone(xs)
	slices.Sort(s)
	return s[len(s)/2]
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
