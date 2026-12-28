package shell

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fakeBoardprobe plays phone-boardprobe: the report it writes on standard
// output, its text on standard error, its exit status.
type fakeBoardprobe struct {
	report map[string]any
	code   int
	err    error
	args   []string
}

func boardprobeItem(id, result string, evidence ...string) map[string]any {
	return map[string]any{"id": id, "section": strings.Split(id, ".")[0], "what": "the " + id, "result": result, "evidence": evidence}
}

func newFakeBoardprobe(items ...map[string]any) *fakeBoardprobe {
	counts := map[string]int{"PASS": 0, "FAIL": 0, "MISSING": 0, "SKIP": 0}
	for _, it := range items {
		counts[it["result"].(string)]++
	}
	return &fakeBoardprobe{report: map[string]any{"tool": "phone-boardprobe", "mode": "probe", "sku": "qemu-t9", "board": "qemuarm64",
		"name": "QEMU", "time": "2026-12-19T05:00:00Z", "kernel": "6.18.0-yocto-standard", "items": items, "counts": counts}}
}

func startFakeBoardprobe(t *testing.T, f *fakeBoardprobe) string {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{"phone-boardprobe", "boardprobe.json"} {
		if err := os.WriteFile(filepath.Join(dir, p), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldCmd, oldPlan, oldRun := boardprobeCmd, boardprobePlan, boardprobeRun
	t.Cleanup(func() { boardprobeCmd, boardprobePlan, boardprobeRun = oldCmd, oldPlan, oldRun })
	boardprobeCmd, boardprobePlan = filepath.Join(dir, "phone-boardprobe"), filepath.Join(dir, "boardprobe.json")
	boardprobeRun = func(_ context.Context, args ...string) ([]byte, []byte, int, error) {
		f.args = args
		said := []byte("phone-boardprobe probe: qemu-t9, board qemuarm64 (QEMU)\nthe text report\n")
		if f.report == nil {
			return nil, said, f.code, f.err
		}
		out, err := json.Marshal(f.report)
		if err != nil {
			t.Fatal(err)
		}
		return out, said, f.code, f.err
	}
	return dir
}

const boardprobeCase = "== probe\nrequire-device\nboardprobe 5000\n"

func boardprobeRunner(t *testing.T) (*Runner, *strings.Builder) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.C.cfg.SKU.ID = "qemu-t9"
	return r, &out
}

func TestBoardprobeStep(t *testing.T) {
	f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS", "linux,dummy-virt"), boardprobeItem("rtc", "PASS"),
		boardprobeItem("suspend.cycle", "SKIP", "the emulator is not suspended", "more"))
	dir := startFakeBoardprobe(t, f)
	r, out := boardprobeRunner(t)
	r.Run(boardprobeCase)
	if got := caseLine(r.Cases); got != "probe PASS" {
		t.Fatalf("got %s: %s\n%s", got, r.Cases[0].Message, out)
	}
	if want := []string{"--json", "--no-suspend", "--plan", filepath.Join(dir, "boardprobe.json")}; !slices.Equal(f.args, want) {
		t.Errorf("phone-boardprobe %q, want %q", f.args, want)
	}
	for _, want := range []string{
		"PHONE-BOARDPROBE qemu-t9 (board qemuarm64, Linux 6.18.0-yocto-standard): 2 PASS, 0 FAIL, 0 MISSING, 1 SKIP\n",
		"  SKIP suspend.cycle (the suspend.cycle): the emulator is not suspended\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out.String(), "the text report") || strings.Contains(out.String(), "dt.tree") {
		t.Errorf("a passing probe's report printed:\n%s", out)
	}

	// Without a phone's SKU (a developer machine), skipped.
	var none strings.Builder
	r = &Runner{C: snapCore(t), Out: &none}
	r.Run(boardprobeCase)
	if got := caseLine(r.Cases); got != "probe SKIP" {
		t.Errorf("got %s on a developer machine", got)
	}
}

func TestBoardprobeStepFailures(t *testing.T) {
	failing := func() *fakeBoardprobe {
		f := newFakeBoardprobe(boardprobeItem("keys.codes", "MISSING", "no input device reports 1 (513)"), boardprobeItem("rtc", "FAIL"),
			boardprobeItem("dt.tree", "PASS"))
		f.code = 1
		return f
	}
	for _, c := range []struct {
		name  string
		f     func() *fakeBoardprobe
		setup func(dir string)
		step  string
		want  string
	}{
		{"an item missing, one failing", failing, nil, "", "boardprobe: FAIL or MISSING: keys.codes rtc"},
		{"no program", failing, func(dir string) { os.Remove(filepath.Join(dir, "phone-boardprobe")) }, "",
			"boardprobe: the development image has no " + "%dir%/phone-boardprobe (phone-fw-boardprobe)"},
		{"no plan", failing, func(dir string) { os.Remove(filepath.Join(dir, "boardprobe.json")) }, "",
			"(phone-sku-boardprobe)"},
		{"another SKU's plan", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.report["sku"] = "qemu-flip"
			return f
		}, nil, "", `is of SKU "qemu-flip", the phone is "qemu-t9"`},
		{"no items", func() *fakeBoardprobe { return newFakeBoardprobe() }, nil, "", "the report has no items"},
		{"exit 0 with an item failing", func() *fakeBoardprobe { f := failing(); f.code = 0; return f }, nil, "",
			"phone-boardprobe exited 0 with 2 items FAIL or MISSING"},
		{"exit 1 with none", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.code = 1
			return f
		}, nil, "", "phone-boardprobe exited 1 with 0 items FAIL or MISSING"},
		{"a bad plan", func() *fakeBoardprobe {
			f := failing()
			f.report, f.code = nil, 2
			return f
		}, nil, "", "boardprobe: phone-boardprobe (exit 2) wrote no report"},
		{"counts not the items'", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.report["counts"] = map[string]int{"PASS": 2}
			return f
		}, nil, "", "the report counts 2 PASS, its items are 1"},
		{"another tool's report", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.report["mode"] = "keys"
			return f
		}, nil, "", `in mode "keys", not phone-boardprobe's probe`},
		{"cut off", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.err = context.DeadlineExceeded
			return f
		}, nil, "", "boardprobe: phone-boardprobe: context deadline exceeded"},
		{"not started", func() *fakeBoardprobe {
			f := newFakeBoardprobe(boardprobeItem("dt.tree", "PASS"))
			f.err = errors.New("exec format error")
			return f
		}, nil, "", "exec format error"},
		{"a word for ms", failing, nil, "boardprobe soon", "usage: boardprobe [ms]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := startFakeBoardprobe(t, c.f())
			if c.setup != nil {
				c.setup(dir)
			}
			step := c.step
			if step == "" {
				step = "boardprobe 5000"
			}
			r, out := boardprobeRunner(t)
			r.Run("== probe\nrequire-device\n" + step + "\n")
			want := strings.ReplaceAll(c.want, "%dir%", dir)
			if got, m := caseLine(r.Cases), r.Cases[0].Message; got != "probe FAIL" || !strings.Contains(m, want) {
				t.Errorf("got %s: %q, want %q\n%s", got, m, want, out)
			}
		})
	}

	startFakeBoardprobe(t, failing())
	r, out := boardprobeRunner(t)
	r.Run(boardprobeCase)
	for _, want := range []string{
		"PHONE-BOARDPROBE qemu-t9 (board qemuarm64, Linux 6.18.0-yocto-standard): 1 PASS, 1 FAIL, 1 MISSING, 0 SKIP\n",
		"  MISSING keys.codes (the keys.codes): no input device reports 1 (513)\n  FAIL rtc (the rtc)\n",
		"phone-boardprobe's report:\nphone-boardprobe probe: qemu-t9, board qemuarm64 (QEMU)\nthe text report\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// The fields the step reads are ones phone-boardprobe's report has
// (boardprobe/report.go), which the Shell does not link.
func TestBoardprobeReportFields(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "boardprobe", "report.go"))
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]bool{}
	for _, m := range regexp.MustCompile(`json:"(\w+)`).FindAllStringSubmatch(string(src), -1) {
		has[m[1]] = true
	}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for i := range typ.NumField() {
			fl := typ.Field(i)
			tag, _, _ := strings.Cut(fl.Tag.Get("json"), ",")
			if !has[tag] {
				t.Errorf("boardprobeReport reads %q, which boardprobe/report.go does not write", tag)
			}
			if el := fl.Type; el.Kind() == reflect.Slice && el.Elem().Kind() == reflect.Struct {
				walk(el.Elem())
			}
		}
	}
	walk(reflect.TypeOf(boardprobeReport{}))
	for _, res := range boardprobeResults {
		if !strings.Contains(string(src), `Result = "`+res+`"`) {
			t.Errorf("no result %s in boardprobe/report.go", res)
		}
	}
}
