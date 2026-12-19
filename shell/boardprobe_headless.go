package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// phone-boardprobe (docs/46-qcm6490-checklist.md §1.5) and the SKU's plan
// it checks the board against: a development image's (phone-fw-boardprobe,
// phone-sku-boardprobe), which a user image leaves out. boardprobeCmd,
// boardprobePlan and boardprobeRun: tests point them elsewhere.
var (
	boardprobeCmd  = "/usr/bin/phone-boardprobe"
	boardprobePlan = "/usr/share/phone/boardprobe.json"
	boardprobeRun  = func(ctx context.Context, args ...string) (out, said []byte, code int, err error) {
		var o, e bytes.Buffer
		cmd := exec.CommandContext(ctx, boardprobeCmd, args...)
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

// boardprobeReport is what the step reads of phone-boardprobe's --json
// report (boardprobe/report.go; the Shell does not link the probe).
type boardprobeReport struct {
	Tool   string `json:"tool"`
	Mode   string `json:"mode"`
	SKU    string `json:"sku"`
	Board  string `json:"board"`
	Kernel string `json:"kernel"`
	Items  []struct {
		ID       string   `json:"id"`
		What     string   `json:"what"`
		Result   string   `json:"result"`
		Evidence []string `json:"evidence"`
	} `json:"items"`
	Counts map[string]int `json:"counts"`
}

var boardprobeResults = []string{"PASS", "FAIL", "MISSING", "SKIP"}

// boardprobeStep is the step boardprobe [ms]: phone-boardprobe --json
// --no-suspend checks the running board against the SKU's plan within ms
// (60 s): the report is the probe's of the phone's SKU, has items and
// counts them, none FAIL or MISSING, and the exit status agrees
// (PHONE-BOARDPROBE: the counts, each item not passing with why). One
// that fails prints the probe's text report.
func (r *Runner) boardprobeStep(arg string) error {
	ms := 60000
	if a := strings.TrimSpace(arg); a != "" {
		n, err := strconv.Atoi(a)
		if err != nil || n <= 0 {
			return errors.New("usage: boardprobe [ms]")
		}
		ms = n
	}
	sku := r.C.cfg.SKU.ID
	if sku == "" {
		return errors.New("boardprobe: no SKU (sku.json): not a phone's image")
	}
	for _, f := range []struct{ path, pkg string }{{boardprobeCmd, "phone-fw-boardprobe"}, {boardprobePlan, "phone-sku-boardprobe"}} {
		if _, err := os.Stat(f.path); err != nil {
			return fmt.Errorf("boardprobe: the development image has no %s (%s): %w", f.path, f.pkg, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ms*max(1, r.Scale))*time.Millisecond)
	defer cancel()
	out, said, code, err := boardprobeRun(ctx, "--json", "--no-suspend", "--plan", boardprobePlan)
	if err != nil {
		return fmt.Errorf("boardprobe: phone-boardprobe: %v: %s", err, lastLines(string(said), 10))
	}
	var rep boardprobeReport
	if err := json.Unmarshal(out, &rep); err != nil {
		return fmt.Errorf("boardprobe: phone-boardprobe (exit %d) wrote no report: %v: %s", code, err, lastLines(string(said), 10))
	}
	switch {
	case rep.Tool != "phone-boardprobe" || rep.Mode != "probe":
		return fmt.Errorf("boardprobe: a report of %q in mode %q, not phone-boardprobe's probe", rep.Tool, rep.Mode)
	case rep.SKU != sku:
		return fmt.Errorf("boardprobe: the plan %s is of SKU %q, the phone is %q", boardprobePlan, rep.SKU, sku)
	case len(rep.Items) == 0:
		return errors.New("boardprobe: the report has no items")
	}
	n := map[string]int{}
	var bad, notes []string
	for _, it := range rep.Items {
		switch it.Result {
		case "FAIL", "MISSING":
			bad = append(bad, it.ID)
		case "PASS":
			n[it.Result]++
			continue
		case "SKIP":
		default:
			return fmt.Errorf("boardprobe: item %s is %q", it.ID, it.Result)
		}
		n[it.Result]++
		why := ""
		if len(it.Evidence) > 0 {
			why = ": " + it.Evidence[0]
		}
		notes = append(notes, fmt.Sprintf("  %s %s (%s)%s", it.Result, it.ID, it.What, why))
	}
	for _, res := range boardprobeResults {
		if rep.Counts[res] != n[res] {
			return fmt.Errorf("boardprobe: the report counts %d %s, its items are %d", rep.Counts[res], res, n[res])
		}
	}
	if want := min(len(bad), 1); code != want {
		return fmt.Errorf("boardprobe: phone-boardprobe exited %d with %d items FAIL or MISSING", code, len(bad))
	}
	fmt.Fprintf(r.Out, "PHONE-BOARDPROBE %s (board %s, Linux %s): %d PASS, %d FAIL, %d MISSING, %d SKIP\n",
		rep.SKU, rep.Board, rep.Kernel, n["PASS"], n["FAIL"], n["MISSING"], n["SKIP"])
	for _, l := range notes {
		fmt.Fprintln(r.Out, l)
	}
	if len(bad) > 0 {
		fmt.Fprintf(r.Out, "phone-boardprobe's report:\n%s", said)
		return fmt.Errorf("boardprobe: FAIL or MISSING: %s", strings.Join(bad, " "))
	}
	return nil
}
