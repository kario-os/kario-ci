package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/hal/sensor"
	"github.com/kario-os/kario/ui"
)

const partsScript = "sleep 10\nsnap 00-boot\n#part a\n== a1\nrequire-env KARIO_TEST_NEVER_SET\nsleep 10\n" +
	"#part b\n== b1\nsleep 10\n#part a\n== a2\nrequire-previous\nsleep 10\n#part c\n== c1\nrequire-previous\nsleep 10\n"

// The device's parallel run (phone-shell --parts) runs some parts of the
// script in one Shell: the boot, then the parts named, each case at its own
// line; a part left for another keeps its "#part" line, so require-previous
// looks back in the case's own part only, as in the whole script.
func TestSelectParts(t *testing.T) {
	if !alone(t) {
		return
	}
	if got, err := ScriptParts(partsScript); err != nil || strings.Join(got, " ") != "a b c" {
		t.Fatalf("parts %q, %v", got, err)
	}
	got, err := SelectParts(partsScript, []string{"c", "a"})
	if err != nil {
		t.Fatal(err)
	}
	want := "sleep 10\nsnap 00-boot\n#part a\n== a1\nrequire-env KARIO_TEST_NEVER_SET\nsleep 10\n" +
		"\n\n\n#part-again a\n== a2\nrequire-previous\nsleep 10\n#part c\n== c1\nrequire-previous\nsleep 10\n"
	if got != want {
		t.Fatalf("selected:\n%s\nwant:\n%s", got, want)
	}
	// A part that is not the script's first waits for the idle screen
	// where the first began, and keeps its own name.
	b, err := SelectParts(partsScript, []string{"b"})
	if want := "sleep 10\nsnap 00-boot\nat sys.idle 5000\n\n\n\n#part b\n== b1\nsleep 10" + strings.Repeat("\n", 9); err != nil || b != want {
		t.Fatalf("selected b (%v):\n%q\nwant:\n%q", err, b, want)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(got)
	if line := caseLine(r.Cases); line != "a1 SKIP, a2 SKIP, c1 PASS" {
		t.Errorf("cases %s\n%s", line, out.String())
	}
	if _, err := SelectParts(partsScript, []string{"a", "d"}); err == nil || !strings.Contains(err.Error(), `no part "d"`) {
		t.Errorf("an unknown part: %v", err)
	}
	if _, err := ScriptParts("sleep 1\n== early\n#part a\n== a1\n"); err == nil {
		t.Error("a case before the first part line was taken")
	}
}

// With the parts at once (SelectParts), the part the script comes back to
// after others goes on in the same Shell. There an --only run takes away
// what the cases it left out would have taken away, as the part's end in
// one Shell does: a case of the part further on does not find it. A whole
// run takes nothing away there.
func TestOnlyTakesAwayWhereThePartComesBack(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "sleep 10\n#part a\n== adds\nfile-put left.txt left\n== drops it\nfiles-drop left.txt\n" +
		"#part b\n== b1\nsleep 10\n#part a\n== later\nfiles left.txt absent 100\n"
	selected, err := SelectParts(script, []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []struct{ only, cases string }{
		{"adds|later", "adds PASS, drops it SKIP, later PASS"},
		{"", "adds PASS, drops it PASS, later PASS"},
	} {
		var out strings.Builder
		r := &Runner{C: snapCore(t), Out: &out}
		if s.only != "" {
			r.Only = regexp.MustCompile(s.only)
		}
		r.Run(selected)
		if got := caseLine(r.Cases); got != s.cases {
			t.Errorf("--only %q: cases %s, want %s\n%s", s.only, got, s.cases, out.String())
		}
		if taken := strings.Contains(out.String(), "left.txt taken away, the run found none of them (#part a left for other parts)"); taken != (s.only != "") {
			t.Errorf("--only %q: taken away where the part comes back %v\n%s", s.only, taken, out.String())
		}
	}
}

// A part starts from the machine's clock and the boot's battery and light,
// whatever the part before it in the same Shell left (the emulator runs
// several parts in one Shell: family came after power's 995 s of timeshift
// and its downtime case ended early), and gets its own back where the
// script returns to it.
func TestPartState(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	type state struct {
		skew  time.Duration
		power int
		lux   float64
	}
	now := func() state {
		st := state{skew: c.clockSkew, power: -1}
		if c.powerOverride != nil {
			st.power = c.powerOverride.Level
		}
		st.lux, _ = c.screen.als.Lux()
		return st
	}
	script := "sleep 10\n#part a\n== a1\ntimeshift 3600\npower 40\nlux 5\n# clock kept for: a2\n#part b\n== b1\nsleep 10\n"
	// A job the boot left due in two hours is due in two in a part as it
	// starts; the part the script returns to gets its own back, one hour
	// left after a's hour.
	c.jobs = []*job{{App: "com.example.none", ID: "sync", Every: 120, Next: c.now().Add(2 * time.Hour)}}
	for _, s := range []struct {
		script string
		want   state
		wait   time.Duration
	}{
		{script, state{0, -1, sensor.SimLux}, 2 * time.Hour},
		{script + "#part a\n== a2\nsleep 10\n", state{time.Hour, 40, 5}, time.Hour},
		{"sleep 10\n#part a\n== a1\nclock-at 06:59:50\n", state{}, 0},
	} {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		if !r.Run(s.script) {
			t.Fatalf("%q:\n%s", s.script, out.String())
		}
		if len(c.jobs) != 1 {
			t.Fatalf("%q: jobs %+v", s.script, c.jobs)
		}
		if wait := c.jobs[0].Next.Sub(c.now()); s.wait != 0 && (wait < s.wait-5*time.Minute || wait > s.wait) {
			t.Errorf("%q: the job is due in %v, want %v", s.script, wait, s.wait)
		}
		got := now()
		if s.want == (state{}) {
			if at := c.now().Format("15:04:05"); at < "06:59:50" || at > "06:59:59" {
				t.Errorf("clock-at 06:59:50: the shell's clock reads %s", at)
			}
			continue
		}
		if got != s.want {
			t.Errorf("%q ends with %+v, want %+v", s.script, got, s.want)
		}
	}
}

// A part begins with the boot's keypad and phone memory, whatever the part
// before it in the same Shell left, and gets its own back where the script
// returns to it. Serially, an --only run that left out the elderly day's
// last case, which puts back the 9-key pad and the 2 GB its first case set,
// had the business day's calendar case type its pinyin on the 9-key pad,
// with no candidates; with the parts at once each part has a Shell of its
// own. A whole run, whose cases put them back, says nothing of it.
func TestPartBeginsWithTheBootsKeypad(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "sleep 10\n#part a\n== nine keys\nkeypad t9\nphone-memory 2048\n" +
		"== evening\nrequire-previous\nphone-memory real\nkeypad qwerty\n#part b\n== full keyboard\nsleep 10\n"
	const said = "#part b begins with keypad qwerty, phone-memory real (#part a left keypad t9, phone-memory 2048)"
	for _, s := range []struct {
		script, only, cases string
		keypad              string
		mb                  int
		says                bool
	}{
		{script, "nine keys|full keyboard", "nine keys PASS, evening SKIP, full keyboard PASS", "qwerty", 0, true},
		{script, "", "nine keys PASS, evening PASS, full keyboard PASS", "qwerty", 0, false},
		{script + "#part a\n== back\nsleep 10\n", "nine keys|full keyboard|back",
			"nine keys PASS, evening SKIP, full keyboard PASS, back PASS", "t9", 2048, true},
	} {
		c := snapCore(t)
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		if s.only != "" {
			r.Only = regexp.MustCompile(s.only)
		}
		r.Run(s.script)
		if got := caseLine(r.Cases); got != s.cases {
			t.Errorf("--only %q: cases %s, want %s\n%s", s.only, got, s.cases, out.String())
		}
		if k, mb := string(c.ime.Keypad()), c.phoneMB; k != s.keypad || mb != s.mb {
			t.Errorf("--only %q: ends with keypad %s, phone memory %d MB, want %s, %d MB\n%s", s.only, k, mb, s.keypad, s.mb, out.String())
		}
		if got := strings.Contains(out.String(), said); got != s.says {
			t.Errorf("--only %q: says %q: %v\n%s", s.only, said, got, out.String())
		}
	}
}

// A job an app scheduled in a part is that part's: one already due when
// the script goes on to another part (QEMU: Weather's, from location,
// started Weather in the background in the middle of another part's case)
// does not run there, and runs back in its own part, on the wait it had
// left.
func TestPartHoldsItsJobs(t *testing.T) {
	if !alone(t) {
		return
	}
	script := "sleep 10\n#part a\n== schedules\njob-add test.still sync 15\ntimeshift 960\n# clock kept for: back\n" +
		"#part b\n== another part\ntimeshift 600\nsleep 1500\njob test.still sync runs 0 100\nclock-reset\n" +
		"#part a\n== back\njob test.still sync runs 0 100\ntimeshift 600\njob test.still sync runs 1 5000\n"
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run(script)
	if line := caseLine(r.Cases); line != "schedules PASS, another part PASS, back PASS" {
		t.Errorf("cases %s\n%s", line, out.String())
	}
}

// An app running since before a part began (the boot ran it: those
// another part started are stopped as it begins) schedules no jobs in the
// part that opens it, as starting there would have: that part takes the
// jobs another part left it, each due a period on, and the other gets its
// own back. An app in front as the part began, or started in it, takes
// none.
func TestPartTakesTheJobsOfAnAppItOpens(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	a := c.AppByID("test.still")
	r := &Runner{C: c, Out: io.Discard}
	a.running, a.started = true, time.Now()
	defer func() { a.running, c.fg = false, nil }()
	r.bootState, r.bootApps = r.partState(), r.appsRunning()
	r.enterPart("a")
	if err := c.scheduleJob(a, ui.JobArgs{ID: "sync", EveryMin: 60, Charging: true}); err != nil {
		t.Fatal(err)
	}
	c.jobs[0].Runs = 2
	c.fg = a
	r.enterPart("b")
	r.takeJobs()
	if len(c.jobs) != 0 {
		t.Fatalf("b has %+v, in front as it began", *c.jobs[0])
	}
	c.fg = nil
	r.takeJobs()
	c.fg = a
	r.takeJobs()
	if len(c.jobs) != 1 || c.jobs[0].Runs != 0 || !c.jobs[0].Charging || c.jobs[0].Next.Sub(c.now()) < 59*time.Minute {
		t.Fatalf("b took %+v", c.jobs)
	}
	raw, _ := json.Marshal(r.parts)
	var carried map[string]partState
	if err := json.Unmarshal(raw, &carried); err != nil {
		t.Fatal(err)
	}
	if j := carried["a"].Jobs; len(j) != 1 || j[0].Job.Runs != 2 || j[0].Wait < 59*time.Minute {
		t.Errorf("a's jobs through a restart in place: %+v", j)
	}
	r.enterPart("a")
	if len(c.jobs) != 1 || c.jobs[0].Runs != 2 || c.jobs[0].Next.Sub(c.now()) < 59*time.Minute {
		t.Fatalf("a got back %+v", c.jobs)
	}
	c.fg = nil
	r.enterPart("c")
	a.started = time.Now()
	c.fg = a
	r.takeJobs()
	if len(c.jobs) != 0 {
		t.Errorf("c took %+v, started in it", *c.jobs[0])
	}
}

// A part begins with each app's banner budget as the boot left it: on the
// emulator several parts share one Shell, and r126's case for the message
// that arrives while phone-smsd is down failed as Messages' sixth banner in a
// minute, the first ones another part's. The part the script returns to gets
// its own back.
func TestPartBeginsWithTheBootsBannerBudget(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	a := c.AppByID("test.still")
	defer func() { c.banner, a.alerts = nil, nil }()
	r := &Runner{C: c, Out: io.Discard}
	r.bootState, r.bootApps = r.partState(), r.appsRunning()
	n := 0
	alerted := func() bool {
		n++
		c.banner = nil
		c.addNotif(a, ui.Notification{ID: fmt.Sprint("n", n), Title: "n"})
		return c.banner != nil
	}
	r.enterPart("a")
	for i := range notifyAlertsPerMinute {
		if !alerted() {
			t.Fatalf("part a: notification %d not alerted", i+1)
		}
	}
	if alerted() {
		t.Fatalf("part a: a sixth notification in the minute alerted")
	}
	r.enterPart("b")
	if !alerted() {
		t.Errorf("part b's first notification held back by part a's banners")
	}
	raw, _ := json.Marshal(r.parts)
	var carried map[string]struct {
		Alerts map[string][]time.Time `json:"alerts"`
	}
	if err := json.Unmarshal(raw, &carried); err != nil {
		t.Fatal(err)
	}
	if got := len(carried["a"].Alerts[a.M.ID]); got != notifyAlertsPerMinute {
		t.Errorf("a's banners through a restart in place: %d, want %d", got, notifyAlertsPerMinute)
	}
	r.enterPart("a")
	if alerted() {
		t.Errorf("back in part a: its spent budget not given back")
	}
}

// A part begins with the clipboard the boot left, empty: on the emulator
// several parts share one Shell, and in r132 the phone part's elder case,
// pressing OK in its reply box's Options to hear a message, pasted the
// code the sms part's case had copied seven minutes before. The part the
// script returns to gets its own back.
func TestPartBeginsWithTheBootsClipboard(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	defer func() { c.clip = clipboard{} }()
	r := &Runner{C: c, Out: io.Discard}
	r.bootState, r.bootApps = r.partState(), r.appsRunning()
	r.enterPart("a")
	c.copyText("482913")
	r.enterPart("b")
	if got := c.clipText(); got != "" {
		t.Errorf("part b found part a's clipboard %q", got)
	}
	raw, _ := json.Marshal(r.parts)
	var carried map[string]struct {
		Clip *struct {
			Text string `json:"text"`
		} `json:"clip"`
	}
	if err := json.Unmarshal(raw, &carried); err != nil {
		t.Fatal(err)
	}
	if clip := carried["a"].Clip; clip == nil || clip.Text != "482913" {
		t.Errorf("a's clipboard through a restart in place: %+v", clip)
	}
	r.enterPart("a")
	if got := c.clipText(); got != "482913" {
		t.Errorf("back in part a, its clipboard is %q", got)
	}
}

// The script's switches the runner does not keep for each part
// (partstate.go) are back where they rest wherever the script goes from one
// part to another, so the next part in the same Shell does not find them
// set. So are the keypad and the phone's memory, which it keeps too: only
// an --only run that leaves out the case putting them back needs that. A
// case that moves the clock (clockMoves) gives it back at its end, or
// names the next case of its part that goes on with it (clockKept).
// Not checked: scan-code, which the developer machine's camera starts with
// as the chat part leaves it.
func TestPartsLeaveSwitchesAtRest(t *testing.T) {
	for _, e := range clockLint(SelftestScript + "\n" + CTSScript) {
		t.Error(e)
	}
	rest := map[string]string{
		"keypad": "keypad qwerty", "fn-layer": "fn-layer", "buttons-only": "buttons-only off", "sku-touch": "sku-touch off", "power-key": "power-key sku",
		"no-light": "no-light off", "no-prox": "no-prox off", "sound-switch": "sound-switch restore", "fingerprint-at": "fingerprint-at own",
		"usb-cable": "usb-cable off", "cell-veth": "cell-veth off", "carddav-net": "carddav-net real",
		"carddav-server": "carddav-server off", "parent-server": "parent-server off", "theft-server": "theft-server off",
		"keep-server": "keep-server off", "vpn-peer": "vpn-peer off", "nfc picker": "nfc picker off",
		"nfc holidays": "nfc holidays none", "tel slow": "tel slow 0", "tel roaming": "tel roaming off",
		"tel card": "tel card in", "tel coverage": "tel coverage on", "thermal": "thermal real", "phone-memory": "phone-memory real",
	}
	set := map[string]string{}
	part := ""
	end := func(n int, next string) {
		if next == part {
			return
		}
		for name, line := range set {
			if line != rest[name] {
				t.Errorf("line %d: part %s goes on to %s with %q (at rest: %q)", n, part, next, line, rest[name])
			}
		}
		clear(set)
	}
	lines := strings.Split(SelftestScript+"\n"+CTSScript, "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, partMark):
			next := strings.TrimSpace(strings.TrimPrefix(l, partMark))
			end(i+1, next)
			part = next
		case strings.HasPrefix(l, "== "):
			end(i+1, part)
		}
		for name := range rest {
			if l == name || strings.HasPrefix(l, name+" ") {
				set[name] = l
			}
		}
	}
	end(len(lines), "(end)")
}

// clockMoves: the steps that move the Shell's clock off the machine's (the
// simulated sleep moves it on to the wake-up); clock-reset gives it back.
var clockMoves = []string{"timeshift ", "clock-at ", "nfc clock ", "ota clock ", "system-sleep on"}

// clockLint is where the cases of script leave the clock moved for the
// cases after them: a case ending with it moved and naming no next case,
// or naming one that is not the next of its part.
func clockLint(script string) []string {
	type kept struct {
		to, by string
		line   int
	}
	var errs []string
	carried := map[string]kept{}
	part, kase, moved, keep, keepLine := "", "", "", "", 0
	end := func(n int) {
		switch {
		case kase == "":
		case keep != "" && moved == "":
			errs = append(errs, fmt.Sprintf("line %d: %q keeps the clock for %q, but gave it back", keepLine, kase, keep))
		case keep != "":
			carried[part] = kept{keep, moved, keepLine}
		case moved != "":
			errs = append(errs, fmt.Sprintf("line %d: %q leaves the clock moved (%s): end it with clock-reset, or name the next case of the part that needs it (%s<its name>)",
				n, kase, moved, clockKept))
		}
		kase, moved, keep = "", "", ""
	}
	lines := strings.Split(script, "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, partMark):
			end(i + 1)
			part = strings.TrimSpace(strings.TrimPrefix(l, partMark))
		case strings.HasPrefix(l, "== "):
			end(i + 1)
			kase = strings.TrimPrefix(l, "== ")
			if k, ok := carried[part]; ok {
				delete(carried, part)
				moved = k.by
				if !strings.HasPrefix(kase, k.to) {
					errs = append(errs, fmt.Sprintf("line %d: the clock is kept for %q, but the next case of part %s is %q", k.line, k.to, part, kase))
				}
			}
		case kase == "":
		case l == "clock-reset":
			moved = ""
		case strings.HasPrefix(l, clockKept):
			keep, keepLine = strings.TrimSpace(strings.TrimPrefix(l, clockKept)), i+1
		default:
			for _, m := range clockMoves {
				if strings.HasPrefix(l, m) {
					moved = l
				}
			}
		}
	}
	end(len(lines))
	for _, p := range slices.Sorted(maps.Keys(carried)) {
		errs = append(errs, fmt.Sprintf("line %d: the clock is kept for %q, but part %s has no case after it", carried[p].line, carried[p].to, p))
	}
	return errs
}

func TestClockLint(t *testing.T) {
	for _, c := range []struct{ script, want string }{
		{"#part a\n== a1\ntimeshift 60\nclock-reset\n== a2\nclock-at 12:00\nnfc clock 09:00\nclock-reset\n", ""},
		{"#part a\n== a1\ntimeshift 60\n== a2\n", `line 4: "a1" leaves the clock moved (timeshift 60)`},
		{"#part a\n== a1\nclock-at 12:00\n#part b\n== b1\n", `line 4: "a1" leaves the clock moved (clock-at 12:00)`},
		{"#part a\n== a1\nsystem-sleep on\nsystem-sleep off\n", `line 5: "a1" leaves the clock moved (system-sleep on)`},
		// Kept for the next case of the part, past another part's.
		{"#part a\n== a1\nalarm-in 120 x\ntimeshift 60\n# clock kept for: a2\n#part b\n== b1\n#part a\n== a2 rings\ntimeshift 60\nclock-reset\n", ""},
		{"#part a\n== a1\ntimeshift 60\n# clock kept for: a2\n== a2\n", `line 6: "a2" leaves the clock moved (timeshift 60)`},
		{"#part a\n== a1\ntimeshift 60\n# clock kept for: a3\n== a2\nclock-reset\n", `line 4: the clock is kept for "a3", but the next case of part a is "a2"`},
		{"#part a\n== a1\ntimeshift 60\nclock-reset\n# clock kept for: a2\n== a2\n", `line 5: "a1" keeps the clock for "a2", but gave it back`},
		{"#part a\n== a1\ntimeshift 60\n# clock kept for: a2\n#part b\n== b1\n", `line 4: the clock is kept for "a2", but part a has no case after it`},
	} {
		got := strings.Join(clockLint(c.script), "\n")
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n%s\nwant %s", c.script, got, firstNonEmpty(c.want, "nothing"))
		}
	}
}

// A file a case puts in Files (file-put) goes again at its end: the
// system's lists of Files show it to the cases after it in its part, and
// to every case after it in the whole script in one Shell (SELFTEST_PARTS=0).
func TestCasesDropTheirFiles(t *testing.T) {
	for _, e := range fileLint(SelftestScript + "\n" + CTSScript) {
		t.Error(e)
	}
}

// fileKept begins a line of a case that leaves a file it put in Files
// there on purpose: the file's name, then why.
const fileKept = "# file kept: "

// fileLint is where the cases of script leave a file they put in Files:
// a file-put that no later files-drop of the same case removes (it removes
// every file whose name has its text) and no fileKept line names.
func fileLint(script string) []string {
	type named struct {
		name string
		line int
	}
	var errs []string
	var put, kept []named
	kase := ""
	end := func() {
		for _, p := range put {
			if !slices.ContainsFunc(kept, func(k named) bool { return k.name == p.name }) {
				errs = append(errs, fmt.Sprintf("line %d: %q leaves %s in Files: files-drop it later in the case, or say why it stays (%s%s <why>)",
					p.line, kase, p.name, fileKept, p.name))
			}
		}
		for _, k := range kept {
			if !slices.ContainsFunc(put, func(p named) bool { return p.name == k.name }) {
				errs = append(errs, fmt.Sprintf("line %d: %q keeps %s in Files, but does not leave it there", k.line, kase, k.name))
			}
		}
		kase, put, kept = "", nil, nil
	}
	for i, l := range strings.Split(script, "\n") {
		l = strings.TrimSpace(l)
		cmd, arg, _ := strings.Cut(l, " ")
		switch {
		case strings.HasPrefix(l, partMark):
			end()
		case strings.HasPrefix(l, "== "):
			end()
			kase = strings.TrimPrefix(l, "== ")
		case kase == "":
		case cmd == "file-put":
			name, _, _ := strings.Cut(strings.TrimSpace(arg), " ")
			if clean, err := cleanFileName(name); err == nil {
				put = append(put, named{clean, i + 1})
			}
		case cmd == "files-drop" && strings.TrimSpace(arg) != "":
			put = slices.DeleteFunc(put, func(p named) bool { return strings.Contains(p.name, strings.TrimSpace(arg)) })
		case strings.HasPrefix(l, fileKept):
			name, why, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(l, fileKept)), " ")
			if strings.TrimSpace(why) == "" {
				errs = append(errs, fmt.Sprintf("line %d: %q keeps %s in Files and says no why", i+1, kase, name))
			}
			kept = append(kept, named{name, i + 1})
		}
	}
	end()
	return errs
}

func TestFileLint(t *testing.T) {
	for _, c := range []struct{ script, want string }{
		{"#part a\n== a1\nfile-put x.vcf BEGIN\nkey enter\nfiles-drop x.vcf\n== a2\nfile-put backup.xml <x/>\nfiles-drop backup\n", ""},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\n== a2\nfiles-drop x.vcf\n", `line 3: "a1" leaves x.vcf in Files`},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\n#part b\n== b1\n", `line 3: "a1" leaves x.vcf in Files`},
		{"#part a\n== a1\nfiles-drop x.vcf\nfile-put x.vcf BEGIN\n", `line 4: "a1" leaves x.vcf in Files`},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\nfile-put y.vcf BEGIN\nfiles-drop y.vcf\n", `line 3: "a1" leaves x.vcf in Files`},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\n# file kept: x.vcf the next case imports it again\n", ""},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\n# file kept: x.vcf\n", `line 4: "a1" keeps x.vcf in Files and says no why`},
		{"#part a\n== a1\nfile-put x.vcf BEGIN\nfiles-drop x.vcf\n# file kept: x.vcf the next case imports it\n", `line 5: "a1" keeps x.vcf in Files, but does not leave it there`},
	} {
		got := strings.Join(fileLint(c.script), "\n")
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n%s\nwant %s", c.script, got, firstNonEmpty(c.want, "nothing"))
		}
	}
}

// A case names an account by its user name ({account <user>}), not by the
// ID its sign-in got: accounts.go numbers them from a sequence the phone
// never reuses, so in the whole script in one Shell the sign-ins of the
// parts before move the number on, which a part on a stack of its own
// never shows (#part carddav after #part store's paid app, 2026-12-14).
func TestScriptNamesNoAccountID(t *testing.T) {
	for _, e := range accountIDLint(SelftestScript + "\n" + CTSScript) {
		t.Error(e)
	}
}

// pinnedAccount is an account's ID in a step: its page (acct:a1) or one of
// its books (a1/b2).
var pinnedAccount = regexp.MustCompile(`\bacct:a[0-9]+\b|\ba[0-9]+/b[0-9]+\b`)

func accountIDLint(script string) []string {
	var errs []string
	for i, l := range strings.Split(script, "\n") {
		if strings.HasPrefix(l, "== ") || strings.HasPrefix(l, "#") {
			continue
		}
		if id := pinnedAccount.FindString(l); id != "" {
			errs = append(errs, fmt.Sprintf("line %d: %s names an account by its ID (%s): name it by its user name, %s<user>}", i+1, l, id, accountRef))
		}
	}
	return errs
}

func TestAccountIDLint(t *testing.T) {
	for _, c := range []struct{ script, want string }{
		{"#part a\n== a1\nat com.phone.settings/acct:{account alice@kario.test}\ncarddav-contact Lei | {account alice@kario.test}/b2\n", ""},
		{"#part a\n== a1\nat com.phone.settings/acct:a1\n", "line 3: at com.phone.settings/acct:a1 names an account by its ID (acct:a1)"},
		{"#part a\n== a1\ncarddav-contact Lei | a12/b1 8000\n", "line 3: carddav-contact Lei | a12/b1 8000 names an account by its ID (a12/b1)"},
	} {
		got := strings.Join(accountIDLint(c.script), "\n")
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n%s\nwant %s", c.script, got, firstNonEmpty(c.want, "nothing"))
		}
	}
}

// A case takes down what it publishes through the store backend: the
// catalogue is the backend's, which in the whole script in one Shell the
// parts after it share, and a part on a stack of its own never shows it
// (#part apps' 49-native-install listed #part store's paid app with its
// price, 2026-12-14). For the same reason no two parts publish the same
// app: the backend refuses one it took down, so whichever part comes
// second in a Shell fails (a case of #part phone published notes, which a
// case of #part store takes down, 2026-12-17).
func TestScriptTakesDownWhatItPublishes(t *testing.T) {
	appID := func(example string) string {
		raw, err := os.ReadFile(filepath.Join("..", "examples", example, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &m); err != nil || m.ID == "" {
			t.Fatalf("examples/%s/manifest.json: no id (%v)", example, err)
		}
		return m.ID
	}
	for _, e := range publishLint(SelftestScript+"\n"+CTSScript, appID) {
		t.Error(e)
	}
}

// publishLint is each store-publish whose app its case does not take down
// (store-takedown) before the case ends, and each case's first store-publish
// of an app another part publishes too; appID is a sample's app ID.
func publishLint(script string, appID func(example string) string) []string {
	var errs []string
	lines := strings.Split(script, "\n")
	listed := map[string]int{} // app ID: the line (from 0) of the case's first store-publish of it
	type publish struct {
		part string
		line int
	}
	first := map[string]publish{} // app ID: the script's first store-publish of it
	part := ""
	end := func() {
		for _, n := range slices.Sorted(maps.Values(listed)) {
			errs = append(errs, fmt.Sprintf("line %d: %s: the case leaves it in the store backend's catalogue, which the parts after it share in one Shell: store-takedown it before the case ends", n+1, lines[n]))
		}
		clear(listed)
	}
	for i, l := range lines {
		f := strings.Fields(l)
		switch {
		case strings.HasPrefix(l, "== ") || strings.HasPrefix(l, "#part"):
			end()
			if name, ok := strings.CutPrefix(l, partMark); ok {
				part = strings.TrimSpace(name)
			}
		case len(f) > 1 && f[0] == "store-publish":
			id := appID(f[1])
			if _, ok := listed[id]; ok {
				continue
			}
			listed[id] = i
			if p, ok := first[id]; !ok {
				first[id] = publish{part, i}
			} else if p.part != part {
				errs = append(errs, fmt.Sprintf("line %d: %s: #part %s publishes it too (line %d), and parts may share a Shell, whose store backend refuses an app it took down: publish an example no other part publishes", i+1, l, p.part, p.line+1))
			}
		case len(f) > 1 && f[0] == "store-takedown":
			delete(listed, f[1])
		}
	}
	end()
	return errs
}

func TestPublishLint(t *testing.T) {
	id := func(example string) string { return "com.example." + example }
	for _, c := range []struct{ script, want string }{
		{"#part a\n== a1\nstore-publish notes 1.0\nstore-publish notes 1.1\nstore-takedown com.example.notes test\n== a2\nsleep 10\n", ""},
		{"#part a\n== a1\nstore-publish gems 1.0\npkg-uninstall com.example.gems\n== a2\nsleep 10\n", "line 3: store-publish gems 1.0: the case leaves it in the store backend's catalogue"},
		{"#part a\n== a1\nstore-publish gems 1.0\n#part b\n== b1\nstore-takedown com.example.gems test\n", "line 3: store-publish gems 1.0: the case leaves it"},
		{"#part a\n== a1\nstore-publish notes 1.0\nstore-publish gems 1.0\nstore-takedown com.example.notes test\n", "line 4: store-publish gems 1.0: the case leaves it"},
		{"#part a\n== a1\nstore-publish notes 1.0\nstore-takedown com.example.notes test\n#part b\n== b1\nstore-publish gems 1.0\nstore-takedown com.example.gems test\n", ""},
		{"#part a\n== a1\nstore-publish notes 1.0\nstore-takedown com.example.notes test\n#part b\n== b1\nstore-publish notes 1.0\nstore-publish notes 1.1\nstore-takedown com.example.notes test\n",
			"line 7: store-publish notes 1.0: #part a publishes it too (line 3), and parts may share a Shell"},
	} {
		got := strings.Join(publishLint(c.script, id), "\n")
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n%s\nwant %s", c.script, got, firstNonEmpty(c.want, "nothing"))
		}
	}
}

// The compatibility cases are a part of their own after the selftest's.
func TestCTSScriptIsAPart(t *testing.T) {
	parts, err := ScriptParts(SelftestScript + "\n" + CTSScript)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range parts {
		if p == "cts" {
			n++
		}
	}
	if parts[len(parts)-1] != "cts" || n != 1 {
		t.Errorf("parts %v", parts)
	}
}
