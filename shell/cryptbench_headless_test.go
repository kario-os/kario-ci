package shell

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/cryptbench"
)

// fakeCryptbench plays phone-cryptbench: each run's report, written as the
// tool writes it, and exit status.
type fakeCryptbench struct {
	reports []*cryptbench.Report
	codes   []int
	err     error
	args    [][]string
}

func cbItem(id string, res cryptbench.Result, what string, evidence ...string) cryptbench.Item {
	return cryptbench.Item{ID: id, Result: res, What: what, Evidence: evidence}
}

func newFakeCryptbench() *fakeCryptbench {
	first := &cryptbench.Report{
		Head: []string{`phone-cryptbench 2026-12-20T05:00:00Z: Linux 6.18.0-yocto-standard, model "linux,dummy-virt", SKU qemu-t9, boot c0ffee00`},
		Items: []cryptbench.Item{
			cbItem("ice.driver", cryptbench.Skip, "no ICE in this boot's kernel log: not a Qualcomm board, or its ICE is off"),
			cbItem("ice.modes", cryptbench.Skip, "vda has no inline encryption engine (no queue/crypto)", "the kernel has blk-crypto-fallback (/proc/config.gz)"),
			cbItem("records", cryptbench.Skip, "no references of an earlier run"),
			cbItem("crypt.policy", cryptbench.Pass, "the device class's policy set and read back on the data file system", "v2 contents 1 names 4 flags 0xb key 00"),
			cbItem("path.data", cryptbench.Pass, "data/device-class: the contents through cpu", `fscrypt: AES-256-XTS using implementation "xts-aes-ce"`),
			cbItem("crypt.locked", cryptbench.Pass, "without the key the file's name is hidden and its contents refused", "listed: AbCd", "open: required key not available"),
			cbItem("records.left", cryptbench.Pass, "ref-1 (1 MiB) left through cpu for the next run to read back"),
			cbItem("scratch.made", cryptbench.Pass, "/dev/loop0 (loop0, 32 MiB) made ext4 with encrypt,stable_inodes, mounted at /run/cryptbench"),
			cbItem("path.scratch", cryptbench.Pass, "scratch/device-class: the contents through cpu", `fscrypt: AES-256-XTS using implementation "xts-aes-ce"`),
			cbItem("scratch.remount", cryptbench.Pass, "the scratch ext4 remounted with inlinecrypt"),
			cbItem("path.scratch-inline", cryptbench.Pass, "scratch/device-class: the contents through fallback", "fscrypt: AES-256-XTS using blk-crypto-fallback"),
			cbItem("inline.same", cryptbench.Pass, "1 MiB written through cpu read back through fallback, and the other way"),
			cbItem("ice.reset", cryptbench.Skip, "no UFS host reset here"),
		},
		Measures: []cryptbench.Measure{
			{Where: "data/plain", Path: cryptbench.PathNone, Op: cryptbench.SeqWrite, Bytes: 8 << 20, Secs: 0.5, CPU: 0.2, Own: 0.1},
			{Where: "scratch/device-class", Inline: true, Path: cryptbench.PathFallback, Op: cryptbench.RandRead, Bytes: 256 * 4096, Ops: 256, Secs: 0.25, CPU: 0.1},
		},
	}
	second := &cryptbench.Report{Items: []cryptbench.Item{
		cbItem("records", cryptbench.Pass, "1 references of earlier runs read back through cpu, 0 of them across the engine and the CPU: all the same"),
		cbItem("crypt.policy", cryptbench.Pass, "the device class's policy set and read back on the data file system"),
	}}
	return &fakeCryptbench{reports: []*cryptbench.Report{first, second}, codes: []int{0, 0}}
}

func (f *fakeCryptbench) set(run int, id string, res cryptbench.Result) {
	for i, it := range f.reports[run].Items {
		if it.ID == id {
			f.reports[run].Items[i].Result = res
		}
	}
}

func startFakeCryptbench(t *testing.T, f *fakeCryptbench) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "phone-cryptbench"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	oldCmd, oldDir, oldRun := cryptbenchCmd, cryptbenchDir, cryptbenchRun
	t.Cleanup(func() { cryptbenchCmd, cryptbenchDir, cryptbenchRun = oldCmd, oldDir, oldRun })
	cryptbenchCmd, cryptbenchDir = filepath.Join(dir, "phone-cryptbench"), filepath.Join(dir, "state")
	cryptbenchRun = func(_ context.Context, args ...string) ([]byte, []byte, int, error) {
		run := len(f.args)
		f.args = append(f.args, args)
		os.MkdirAll(cryptbenchDir, 0o700)
		said := []byte("phone-cryptbench: done\n")
		if f.err != nil {
			return nil, said, -1, f.err
		}
		if run >= len(f.reports) || f.reports[run] == nil {
			return nil, said, 2, nil
		}
		var b bytes.Buffer
		f.reports[run].WriteText(&b)
		return b.Bytes(), said, f.codes[run], nil
	}
	return dir
}

const cryptbenchCase = "== crypt\nrequire-device\ncryptbench 5000\n"

func cryptbenchRunner(t *testing.T) (*Runner, *strings.Builder) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.C.cfg.SKU.ID = "qemu-t9"
	return r, &out
}

func TestCryptbenchStep(t *testing.T) {
	f := newFakeCryptbench()
	dir := startFakeCryptbench(t, f)
	r, out := cryptbenchRunner(t)
	r.Run(cryptbenchCase)
	if got := caseLine(r.Cases); got != "crypt PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out.String())
	}
	state := filepath.Join(dir, "state")
	want := [][]string{
		{"--dir", state, "--out", "-", "--size", "8", "--random", "256", "--ref", "1", "--loop", "32"},
		{"--dir", state, "--out", "-", "--size", "1", "--random", "16", "--ref", "1"},
	}
	if !slices.EqualFunc(f.args, want, slices.Equal) {
		t.Errorf("phone-cryptbench %q, want %q", f.args, want)
	}
	for _, s := range []string{
		"PHONE-CRYPTBENCH data cpu, loop device cpu without inlinecrypt and fallback with it, the same both ways; the reference read back " +
			"(1 references of earlier runs read back through cpu, 0 of them across the engine and the CPU: all the same); 9 PASS, 4 SKIP\n",
		"  measure data/plain inlinecrypt=off path=none seq-write 16.8 MB/s 0.50 s cpu 0.20 s own 0.10 s\n",
		"  measure scratch/device-class inlinecrypt=on path=fallback rand-read 1024 IOPS 0.25 s cpu 0.10 s own 0.00 s\n",
	} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no %q in\n%s", s, out.String())
		}
	}
	if strings.Contains(out.String(), "report (run") {
		t.Errorf("a passing run's report printed:\n%s", out.String())
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s left: %v", state, err)
	}
}

func TestCryptbenchStepFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		f     func(f *fakeCryptbench)
		setup func(dir string)
		step  string
		want  string
	}{
		{"the class does not lock", func(f *fakeCryptbench) { f.set(0, "crypt.locked", cryptbench.Fail); f.codes[0] = 1 }, nil, "",
			"cryptbench: run 1: crypt.locked FAIL: without the key"},
		{"another check fails", func(f *fakeCryptbench) { f.set(0, "ice.driver", cryptbench.Fail); f.codes[0] = 1 }, nil, "",
			"cryptbench: run 1: ice.driver FAIL: no ICE"},
		{"no inline path", func(f *fakeCryptbench) { f.set(0, "path.scratch-inline", cryptbench.Skip) }, nil, "",
			"run 1: path.scratch-inline SKIP: scratch/device-class: the contents through fallback"},
		{"a check missing", func(f *fakeCryptbench) { f.reports[0].Items = f.reports[0].Items[:11] }, nil, "",
			"run 1: inline.same missing: "},
		{"the reference differs", func(f *fakeCryptbench) { f.set(1, "records", cryptbench.Fail); f.codes[1] = 1 }, nil, "",
			"run 2: records FAIL: 1 references"},
		{"exit 0 with a FAIL", func(f *fakeCryptbench) { f.set(0, "inline.same", cryptbench.Fail) }, nil, "",
			"phone-cryptbench exited 0 with 1 checks FAIL"},
		{"exit 1 with none", func(f *fakeCryptbench) { f.codes[1] = 1 }, nil, "",
			"phone-cryptbench exited 1 with 0 checks FAIL"},
		{"a wrong flag", func(f *fakeCryptbench) { f.reports[0] = nil }, nil, "",
			"cryptbench: phone-cryptbench (exit 2) wrote no report: no checks"},
		{"cut off", func(f *fakeCryptbench) { f.err = context.DeadlineExceeded }, nil, "",
			"cryptbench: phone-cryptbench: context deadline exceeded"},
		{"no program", nil, func(dir string) { os.Remove(filepath.Join(dir, "phone-cryptbench")) }, "",
			"cryptbench: the development image has no %dir%/phone-cryptbench (phone-fw-cryptbench)"},
		{"a word for ms", nil, nil, "cryptbench soon", "usage: cryptbench [ms]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeCryptbench()
			if c.f != nil {
				c.f(f)
			}
			dir := startFakeCryptbench(t, f)
			if c.setup != nil {
				c.setup(dir)
			}
			step := c.step
			if step == "" {
				step = "cryptbench 5000"
			}
			r, out := cryptbenchRunner(t)
			r.Run("== crypt\nrequire-device\n" + step + "\n")
			want := strings.ReplaceAll(c.want, "%dir%", dir)
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "crypt FAIL" || !strings.Contains(m, want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, want, out.String())
			}
			if strings.Contains(c.want, " FAIL: ") && !strings.Contains(out.String(), "phone-cryptbench's report (run ") {
				t.Errorf("a failing run's report not printed:\n%s", out.String())
			}
		})
	}
}

// The step reads phone-cryptbench's text report as cryptbench/report.go
// writes it: its checks' lines, not their evidence; a check that fails
// once is FAIL; counts that are not the checks' are no report.
func TestParseCryptbenchReport(t *testing.T) {
	rep := &cryptbench.Report{Items: []cryptbench.Item{
		cbItem("path.data", cryptbench.Pass, "data/device-class: the contents through cpu", "PASS path.fake evidence that looks like a check"),
		cbItem("crypt.policy", cryptbench.Pass, "set"),
		cbItem("crypt.policy", cryptbench.Fail, "not on the inline mount"),
		cbItem("crypt.policy", cryptbench.Pass, "set again"),
	}}
	var b bytes.Buffer
	rep.WriteText(&b)
	got, err := parseCryptbenchReport(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.results) != 2 || got.results["crypt.policy"] != "FAIL" || got.whats["crypt.policy"] != "not on the inline mount" ||
		got.n["PASS"] != 3 || got.n["FAIL"] != 1 || len(got.measures) != 0 {
		t.Errorf("%+v", got)
	}
	for _, c := range []struct{ text, want string }{
		{strings.Replace(b.String(), "3 PASS", "4 PASS", 1), "the report counts 4 PASS, its checks are 3"},
		{strings.Replace(b.String(), "\n3 PASS, 1 FAIL, 0 SKIP\n", "\n", 1), "no counts"},
		{"phone-cryptbench: not root\n", "no checks"},
	} {
		if _, err := parseCryptbenchReport(c.text); err == nil || err.Error() != c.want {
			t.Errorf("%v, want %s", err, c.want)
		}
	}
}
