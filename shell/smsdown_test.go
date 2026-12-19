package shell

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// e2eSlowEnv and e2eSpentEnv tell the children of
// TestSMSDownCaseOnASlowRunner and TestSMSDownCaseWithBannersSpent to run.
const (
	e2eSlowEnv  = "KARIO_E2E_SLOW"
	e2eSpentEnv = "KARIO_E2E_SPENT"
)

// The case of a message that comes while phone-smsd is down checks that
// telephonyd holds it (tel pending 1) until the next smsd takes it. It
// killed smsd first, and the supervisor (500 ms here, RestartSec=1 on a
// phone) started the next one, which took the message and acknowledged it
// before a runner a loaded machine held up looked: the whole go test
// ./shell at load 9 failed so (2026-12-04). Here each of the case's steps
// comes a second late.
func TestSMSDownCaseOnASlowRunner(t *testing.T) { smsDownChild(t, e2eSlowEnv, smsDownCaseSlow) }

// The cases of the sms part before that one show four or five SMS banners
// within the minute: the first case's resend fails again, with a banner
// when that comes after the case left Messages. Five are all Messages gets
// (notifyAlertsPerMinute): its own did not come and its wait failed, in 2
// of release chain r126's 4 runs on QEMU. Here it comes after five
// banners.
func TestSMSDownCaseWithBannersSpent(t *testing.T) {
	smsDownChild(t, e2eSpentEnv, smsDownCaseSpent)
}

// smsDownChild runs child in a child process of the test binary, which
// sees env set and starts an end-to-end stack of its own.
func smsDownChild(t *testing.T, env string, child func(*testing.T)) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(env) != "" {
		child(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, env+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	if r.err == nil && bytes.Contains(r.out, []byte("--- SKIP: "+t.Name()+" ")) {
		t.Skip("\n" + string(r.out))
	}
	r.report(t)
}

// smsDownCaseSlow is TestSMSDownCaseOnASlowRunner in its child: the boot,
// then the case with a second's sleep after each step; then a case that
// fails with smsd stopped, which leaves it running for the cases after it.
func smsDownCaseSlow(t *testing.T) {
	c, _ := e2eStack(t)
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	name, steps := smsDownCase(t, SelftestScript)
	var late []string
	for _, l := range steps {
		late = append(late, l)
		if l != "" && !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "require-") {
			late = append(late, "sleep 1000")
		}
	}
	script := boot + "\nat sys.idle 5000\n" + name + "\n" + strings.Join(late, "\n") + "\n"
	var out strings.Builder
	if !(&Runner{C: c, Out: &out, Scale: raceScale}).Run(script) {
		t.Fatalf("each step a second late:\n%s", out.String())
	}
	t.Log("\n" + out.String())

	out.Reset()
	if (&Runner{C: c, Out: &out, Scale: raceScale}).Run("== fails with phone-smsd stopped\nsms-stop\nat sys.nowhere 100\n") {
		t.Fatalf("the case passed:\n%s", out.String())
	}
	if _, err := c.SMSState(); err != nil {
		t.Errorf("phone-smsd after a case that failed with it stopped: %v\n%s", err, out.String())
	}
}

// smsDownCaseSpent is TestSMSDownCaseWithBannersSpent in its child: the
// boot, Messages' banners of the minute spent, then the case.
func smsDownCaseSpent(t *testing.T) {
	c, _ := e2eStack(t)
	boot, _, _ := strings.Cut(SelftestScript, "\n"+partMark)
	var out strings.Builder
	if !(&Runner{C: c, Out: &out, Scale: raceScale}).Run(boot + "\nat sys.idle 5000\n") {
		t.Fatalf("the boot:\n%s", out.String())
	}
	msgs := c.smsApp()
	if msgs == nil || msgs.M.ID != appMessages {
		t.Fatalf("%s does not notify the messages", appMessages)
	}
	msgs.alerts = slices.Repeat([]time.Time{c.now()}, notifyAlertsPerMinute)
	name, steps := smsDownCase(t, SelftestScript)
	out.Reset()
	r := &Runner{C: c, Out: &out, Scale: raceScale}
	r.Run(name + "\n" + strings.Join(steps, "\n") + "\n")
	switch {
	case len(r.Cases) == 1 && r.Cases[0].Status == "SKIP":
		t.Skip(r.Cases[0].Message)
	case len(r.Cases) != 1 || r.Cases[0].Status != "PASS":
		t.Fatalf("after %d banners of Messages within the minute:\n%s", notifyAlertsPerMinute, out.String())
	}
	t.Log("\n" + out.String())
}

// smsDownCase is the case of script that takes phone-smsd away (sms-kill,
// sms-stop) before it waits for telephonyd to hold a message for it: its
// title line and its steps.
func smsDownCase(t *testing.T, script string) (string, []string) {
	var found []int
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "== ") {
			continue
		}
		away := false
		for _, s := range lines[i+1:] {
			if strings.HasPrefix(s, "== ") || strings.HasPrefix(s, partMark) {
				break
			}
			away = away || strings.HasPrefix(s, "sms-kill") || strings.HasPrefix(s, "sms-stop")
			if away && strings.HasPrefix(s, "tel pending 1") {
				found = append(found, i)
				break
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d cases take phone-smsd away before tel pending 1 (lines %v), not 1", len(found), found)
	}
	i := found[0]
	end := i + 1
	for end < len(lines) && !strings.HasPrefix(lines[end], "== ") && !strings.HasPrefix(lines[end], partMark) {
		end++
	}
	return lines[i], lines[i+1 : end]
}
