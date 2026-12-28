package shell

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// draftID is a fake app (TestFakeApp) whose first page is a list and
// whose second takes a draft; ended in the background it hands over the
// page it was on and a new process rebuilds it, the draft coming back
// from the Shell, as a real app's does.
const draftID = "test.draft"

func draftApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	list := ui.Screen{ID: "list", Title: "Drafts", Body: []ui.Node{{Kind: ui.KindItem, ID: "new", Title: "New draft",
		Actions: []ui.Action{{ID: "write", Label: "Write", Primary: true}}}}}
	edit := ui.Screen{ID: "edit", Title: "Draft", Body: []ui.Node{{Kind: ui.KindInput, ID: "text", Placeholder: "Write here", Keyboard: "number"}}}
	app.OnSave = func() any { return app.Top() }
	app.OnStart = func(string) {
		app.Reset(list)
		var top string
		if app.Restore(&top) && top == edit.ID {
			app.Push(edit)
		}
	}
	app.OnAction = func(e sdk.ActionEvent) {
		if e.Screen == list.ID {
			app.Push(edit)
		}
	}
	_ = app.Run()
	return 0
}

// slowSaveID saves on its way out, once the end has come: it writes
// slowSaveFile into its data directory slowSaveFor later, longer than Stop
// running's grace, as a store's writes take on a busy disk.
const (
	slowSaveID   = "test.slowsave"
	slowSaveFile = "saved"
	slowSaveFor  = endGrace + 2*time.Second
)

func slowSaveApp() int {
	// The process the Shell started (TestFakeApp): its connection, not sdktest's.
	app, err := sdk.New()
	if err != nil {
		return 2
	}
	app.OnStart = func(string) {
		app.Reset(ui.Screen{ID: "main", Title: "Slow save", Body: []ui.Node{{Kind: ui.KindText, Text: "Saves on its way out"}}})
	}
	_ = app.Run()
	time.Sleep(slowSaveFor)
	if err := os.WriteFile(dataFile(slowSaveFile), []byte("saved"), 0o600); err != nil {
		return 1
	}
	return 0
}

// A part switch ends the apps the part left as Stop running does, and
// lets each finish the save under way however long this machine's disk
// takes for it: the chat sample's store was still writing a transfer
// when Stop running's grace ran out at a part switch, and #part chat,
// coming back to it later, opened a conversation without it (a whole
// make selftest beside another tree's pixel selftest, 2026-12-08). The
// run says how long such an end took.
func TestPartSwitchLetsTheSaveFinish(t *testing.T) {
	if !alone(t) {
		return
	}
	rig := newHostileRig(t, map[string]string{slowSaveID: ""})
	var out strings.Builder
	r := &Runner{C: rig.c, Out: &out}
	script := "sleep 10\n#part a\n== opens it\nat sys.idle 5000\ntype /\ntype " + slowSaveID + "\nkey enter\nat " + slowSaveID +
		"/main 30000\nkey f4\nat sys.idle\n#part b\n== b1\nsleep 10\n"
	ok := r.Run(script)
	if line := caseLine(r.Cases); !ok || line != "opens it PASS, b1 PASS" {
		t.Fatalf("cases %s\n%s", line, out.String())
	}
	if _, err := os.Stat(filepath.Join(rig.state, "apps", slowSaveID, slowSaveFile)); err != nil {
		t.Fatalf("the save under way at the part switch is lost (%v):\n%s", err, out.String())
	}
	if ended, itself := rig.c.EndedItself(slowSaveID); !ended || !itself {
		t.Fatalf("EndedItself = %v, %v:\n%s", ended, itself, out.String())
	}
	said := regexp.MustCompile(`(?m)^  #part b begins as on a fresh boot: stopped ` + regexp.QuoteMeta(slowSaveID) + `; ` +
		regexp.QuoteMeta(slowSaveID) + ` took (\d+\.\d)s to end$`)
	m := said.FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("the run does not say how long the end took:\n%s", out.String())
	}
	if took, _ := time.ParseDuration(m[1] + "s"); took < slowSaveFor {
		t.Errorf("the run says the end took %s, the save alone %s:\n%s", took, slowSaveFor, out.String())
	}
}

// A part that begins after another in one Shell (QEMU: the parts one
// machine got) finds running only the apps the boot ran, and no
// tombstone: night pass 268's r113 put #part phone after #part radio on
// one machine, radio's vCard case left Contacts searching "zj", phone's
// case opened it on "found (0)" where it waited for the list, and the
// machine's run stopped there. Here a part leaves an app on its second
// page with a draft typed, running or ended in the background; the next
// part's first case opens it on its first page. The run says what went;
// an app the boot ran is left alone, and so it is after a restart in
// place, which hands the next Shell the apps running then.
func TestPartBeginsWithTheBootsApps(t *testing.T) {
	if !alone(t) {
		return
	}
	open := "type /\ntype " + draftID + "\nkey enter\nat " + draftID + "/list 30000\n"
	script := func(leave string) string {
		return "sleep 10\n#part a\n== leaves a draft\nat sys.idle 5000\n" + open + "key enter\nat " + draftID + "/edit\n" +
			"type 2046\nwait 2046\nkey f4\nat sys.idle\n" + leave + "#part b\n== opens it afresh\n" + open + "gone 2046 1000\nkey f4\nat sys.idle\n"
	}
	for _, s := range []struct{ name, leave, said string }{
		{"running", "", "stopped " + draftID},
		{"tombstone", "lowmem-kill " + draftID + "\nappstate " + draftID + " stopped\n", "forgot the tombstone of " + draftID},
	} {
		t.Run(s.name, func(t *testing.T) {
			rig := newHostileRig(t, map[string]string{draftID: ""})
			boot := rig.launch(probeID)
			rig.c.GoHome()
			pid := boot.proc.Pid
			var out strings.Builder
			r := &Runner{C: rig.c, Out: &out}
			ok := r.Run(script(s.leave))
			if line := caseLine(r.Cases); !ok || line != "leaves a draft PASS, opens it afresh PASS" {
				t.Fatalf("cases %s\n%s", line, out.String())
			}
			said := "  #part b begins as on a fresh boot: " + s.said + "\n"
			if !strings.Contains(out.String(), said) || strings.Count(out.String(), "begins as on a fresh boot") != 1 {
				t.Errorf("the run does not say once %q:\n%s", said, out.String())
			}
			if !boot.running || boot.proc.Pid != pid {
				t.Fatalf("the app the boot ran was stopped (running %v, pid %d, was %d)", boot.running, boot.proc.Pid, pid)
			}
			if s.name != "running" {
				return
			}
			raw, _ := json.Marshal(r.resume(Resume{Case: "(setup)"}))
			path := filepath.Join(t.TempDir(), "resume.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := LoadResume(path)
			if err != nil || !slices.Equal(res.BootApps, []string{probeID}) {
				t.Fatalf("resume %+v, %v", res, err)
			}
			out.Reset()
			r = &Runner{C: rig.c, Out: &out, Resume: res}
			if !r.Run("#part c\n== c1\nsleep 10\n#part d\n== d1\nsleep 10\n") {
				t.Fatalf("after the restart:\n%s", out.String())
			}
			if !strings.Contains(out.String(), "  #part d begins as on a fresh boot: stopped "+draftID+"\n") || !boot.running || boot.proc.Pid != pid {
				t.Errorf("after the restart (the boot's app running %v):\n%s", boot.running, out.String())
			}
		})
	}
}

// appstate <app> stopped passes once the Shell has taken the app's exit
// in, not as soon as the kernel has reaped it: in between, a whole run's
// #part b boundary still found test.draft running and stopped it instead
// of forgetting its tombstone (TestPartBeginsWithTheBootsApps/tombstone,
// 2026-12-07). Here the loop does not run from the kill to the step.
func TestAppStateStoppedWaitsForTheExit(t *testing.T) {
	if !alone(t) {
		return
	}
	rig := newHostileRig(t, map[string]string{draftID: ""})
	a := rig.launch(draftID)
	if err := rig.c.KillApp(draftID); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(fakeAppHello); rig.c.ProcState(draftID) != ui.PlayStopped; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s is still %s", draftID, rig.c.ProcState(draftID))
		}
	}
	if !a.running {
		t.Fatal("the Shell took the exit in without its loop")
	}
	r := &Runner{C: rig.c, Out: io.Discard}
	if err := r.step("appstate", draftID+" stopped 3000"); err != nil {
		t.Fatal(err)
	}
	if a.running {
		t.Fatalf("appstate %s stopped passed while the Shell still had it running", draftID)
	}
}

// appstop of an app the system's memory has just ended passes, and says
// so: the soak at 532 MB stopped after a round whenever the low-memory
// killer had ended a frozen app the round then stopped, its process gone
// and its exit not yet taken in ("appstop com.phone.clock: os: process
// already finished", all three of wt-zrammeasure's 532 MB soak stops,
// 2026-12-20). An app that ended otherwise, a crash, still fails the step,
// and its crash is recorded: the step's kill no longer marks a process it
// could not kill as killed. With the cgroup freezer, as on the phone,
// ProcState reads the app's group, not its process.
func TestAppStopOfAnAppEndedForMemory(t *testing.T) {
	const id = "test.still"
	for _, tc := range []struct {
		name, end, events, said string
		lowMem                  bool
	}{
		{"low-memory killer", "exit 0", "", "(the low-memory killer: memory low (available 1024 of 1048576 kB", true},
		{"kernel OOM killer", "kill -9 $$", "oom 0\noom_kill 1\n", "(the kernel's OOM killer: the system ran short of memory)", false},
		{"crash", "exit 3", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := snapCore(t)
			c.SimulatedMemoryOnly()
			base := t.TempDir()
			if tc.events != "" {
				dir := filepath.Join(base, "app."+id)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "memory.events"), []byte(tc.events), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c.cg = &cgroups{base: base, feat: cgFeatures{Freezer: true}}
			cmd := exec.Command("/bin/sh", "-c", "read x; "+tc.end)
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
			a := c.appByID(id)
			a.running, a.ready, a.proc = true, true, cmd.Process
			a.stack = []*View{newView(ui.Screen{ID: "main", Title: "Still"})}
			if tc.lowMem {
				c.SimulateLowMemory(1)
				c.checkMemory()
				if !a.ending {
					t.Fatal("the low-memory killer did not end it")
				}
			}
			in.Close()
			exit := cmd.Wait()
			c.Post(func() { c.appExited(a, exit) })
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			err = r.step("appstop", id)
			said := regexp.MustCompile(`(?m)^  appstop ` + regexp.QuoteMeta(id) +
				`: already ended for memory at \d\d:\d\d:\d\d\.\d{3} (.*)$`).FindStringSubmatch(out.String())
			if tc.said == "" {
				if err == nil || !strings.Contains(err.Error(), "not for memory (exit status 3)") || said != nil {
					t.Fatalf("appstop of a crashed app: %v\n%s", err, out.String())
				}
				r.waitFor(func(string) bool { return !a.running }, 5000)
				if cs := c.Crashes(); len(cs) != 1 || cs[0].App != id {
					t.Fatalf("crash records %+v", cs)
				}
				return
			}
			if err != nil || said == nil || !strings.HasPrefix(said[1], tc.said) {
				t.Fatalf("appstop: %v\n%s", err, out.String())
			}
			if a.running || a.tomb != nil || len(c.Crashes()) != 0 {
				t.Fatalf("after appstop: running %v, tombstone %v, crashes %+v", a.running, a.tomb != nil, c.Crashes())
			}
		})
	}
}

// Two parts in one Shell that leave no app the boot did not run: nothing
// is stopped, and the run says nothing.
func TestPartBeginsQuietlyWithNothingToStop(t *testing.T) {
	if !alone(t) {
		return
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	if !r.Run("sleep 10\n#part a\n== a1\nsleep 10\n#part b\n== b1\nsleep 10\n") {
		t.Fatal(out.String())
	}
	if strings.Contains(out.String(), "#part") {
		t.Errorf("the run says:\n%s", out.String())
	}
}
