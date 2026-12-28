package shell

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// phone-cryptbench (43-phone-partitions.md §11.7, §11.8): a development
// image's (phone-fw-cryptbench), which a user image leaves out.
// cryptbenchCmd, cryptbenchDir and cryptbenchRun: tests point them
// elsewhere.
var (
	cryptbenchCmd = "/usr/bin/phone-cryptbench"
	cryptbenchDir = "/var/lib/cryptbench-selftest"
	cryptbenchRun = func(ctx context.Context, args ...string) (out, said []byte, code int, err error) {
		var o, e bytes.Buffer
		cmd := exec.CommandContext(ctx, cryptbenchCmd, args...)
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		if ctx.Err() != nil {
			return o.Bytes(), e.Bytes(), -1, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code, err = exit.ExitCode(), nil
		}
		return o.Bytes(), e.Bytes(), code, err
	}
)

// cryptbenchReport is what the step reads of phone-cryptbench's text
// report (cryptbench/report.go's WriteText; the Shell does not link the
// tool): each check's result and line, the measurements, the counts.
type cryptbenchReport struct {
	results  map[string]string
	whats    map[string]string
	n        map[string]int
	counted  map[string]int
	measures []string
}

var (
	cryptbenchCheck  = regexp.MustCompile(`^(PASS|FAIL|SKIP) +(\S+) +(.*)$`)
	cryptbenchCounts = regexp.MustCompile(`^(\d+) PASS, (\d+) FAIL, (\d+) SKIP$`)
	cryptbenchPath   = regexp.MustCompile(`the contents through (\w+)`)
)

func parseCryptbenchReport(text string) (*cryptbenchReport, error) {
	rep := &cryptbenchReport{results: map[string]string{}, whats: map[string]string{}, n: map[string]int{}}
	section := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "== ") {
			section = strings.Fields(l)[1]
			continue
		}
		if m := cryptbenchCounts.FindStringSubmatch(l); m != nil {
			rep.counted = map[string]int{}
			for i, res := range []string{"PASS", "FAIL", "SKIP"} {
				rep.counted[res], _ = strconv.Atoi(m[i+1])
			}
			continue
		}
		switch section {
		case "Checks":
			if m := cryptbenchCheck.FindStringSubmatch(l); m != nil {
				rep.n[m[1]]++
				if rep.results[m[2]] != "FAIL" {
					rep.results[m[2]], rep.whats[m[2]] = m[1], m[3]
				}
			}
		case "Measurements":
			if strings.HasPrefix(l, "measure ") {
				rep.measures = append(rep.measures, l)
			}
		}
	}
	switch {
	case len(rep.results) == 0:
		return nil, errors.New("no checks")
	case rep.counted == nil:
		return nil, errors.New("no counts")
	}
	for _, res := range []string{"PASS", "FAIL", "SKIP"} {
		if rep.counted[res] != rep.n[res] {
			return nil, fmt.Errorf("the report counts %d %s, its checks are %d", rep.counted[res], res, rep.n[res])
		}
	}
	return rep, nil
}

// cryptbenchStep is the step cryptbench [ms]: phone-cryptbench twice
// within ms (300 s) on a directory of its own on the data file system,
// which goes at the end. The first run measures a plain directory and the
// device class's there, and the device class's on a loop device's ext4
// without inlinecrypt and with it; the second reads back the reference
// the first left. No check fails and the exit status agrees; the class's
// policy holds and locks, each path is the one the kernel logged (the
// data's the CPU's, the loop device's with inlinecrypt the block layer's
// fallback where the kernel has it), what each way wrote the other reads
// back the same, as the reference (PHONE-CRYPTBENCH: the paths, each
// measurement). One that fails prints the tool's report.
func (r *Runner) cryptbenchStep(arg string) error {
	ms := 300000
	if a := strings.TrimSpace(arg); a != "" {
		n, err := strconv.Atoi(a)
		if err != nil || n <= 0 {
			return errors.New("usage: cryptbench [ms]")
		}
		ms = n
	}
	if _, err := os.Stat(cryptbenchCmd); err != nil {
		return fmt.Errorf("cryptbench: the development image has no %s (phone-fw-cryptbench): %w", cryptbenchCmd, err)
	}
	defer os.RemoveAll(cryptbenchDir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms*max(1, r.Scale))*time.Millisecond)
	defer cancel()
	runs := []struct {
		args []string
		pass []string
	}{
		{[]string{"--size", "8", "--random", "256", "--ref", "1", "--loop", "32"},
			[]string{"crypt.policy", "crypt.locked", "path.data", "records.left", "scratch.made", "path.scratch", "scratch.remount", "path.scratch-inline", "inline.same"}},
		{[]string{"--size", "1", "--random", "16", "--ref", "1"}, []string{"records"}},
	}
	var reps []*cryptbenchReport
	for i, run := range runs {
		out, said, code, err := cryptbenchRun(ctx, append([]string{"--dir", cryptbenchDir, "--out", "-"}, run.args...)...)
		if err != nil {
			return fmt.Errorf("cryptbench: phone-cryptbench: %v: %s", err, lastLines(string(said), 10))
		}
		rep, err := parseCryptbenchReport(string(out))
		if err != nil {
			return fmt.Errorf("cryptbench: phone-cryptbench (exit %d) wrote no report: %v: %s", code, err, lastLines(string(said), 10))
		}
		if want := min(rep.n["FAIL"], 1); code != want {
			return fmt.Errorf("cryptbench: phone-cryptbench exited %d with %d checks FAIL", code, rep.n["FAIL"])
		}
		var bad []string
		for _, id := range run.pass {
			if res := rep.results[id]; res != "PASS" {
				bad = append(bad, fmt.Sprintf("%s %s: %s", id, cmp.Or(res, "missing"), rep.whats[id]))
			}
		}
		for _, id := range slices.Sorted(maps.Keys(rep.results)) {
			if rep.results[id] == "FAIL" && !slices.Contains(run.pass, id) {
				bad = append(bad, fmt.Sprintf("%s FAIL: %s", id, rep.whats[id]))
			}
		}
		if len(bad) > 0 {
			fmt.Fprintf(r.Out, "phone-cryptbench's report (run %d):\n%s", i+1, out)
			return fmt.Errorf("cryptbench: run %d: %s", i+1, strings.Join(bad, "; "))
		}
		reps = append(reps, rep)
	}
	path := func(id string) string {
		if m := cryptbenchPath.FindStringSubmatch(reps[0].whats[id]); m != nil {
			return m[1]
		}
		return "?"
	}
	fmt.Fprintf(r.Out, "PHONE-CRYPTBENCH data %s, loop device %s without inlinecrypt and %s with it, the same both ways; the reference read back (%s); %d PASS, %d SKIP\n",
		path("path.data"), path("path.scratch"), path("path.scratch-inline"), reps[1].whats["records"], reps[0].n["PASS"], reps[0].n["SKIP"])
	for _, m := range reps[0].measures {
		fmt.Fprintln(r.Out, "  "+m)
	}
	return nil
}
