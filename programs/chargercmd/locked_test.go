package chargercmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/hal/power"
	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/ui"
)

// shellWhy is what phone-datakeys says of shell/ swapped for a plain one.
const shellWhy = "shell: not encrypted and not empty, listed as de"

const lockedAdvice = "Restart the phone. If its data is still locked, erase it in rescue mode: hold volume down and the power key " +
	"while the phone starts, then choose “Erase all data”. This deletes everything on the phone."

// failedAdvice is the advice where phone-datakeys failed: no erase.
const failedAdvice = "Restart the phone. If this keeps happening, take the phone to service."

type lockedRig struct {
	d    *dataLocked
	scr  *fakeScreen
	acts []string
	logs []string
	fail error
	t0   time.Time
}

func newLockedRig(t *testing.T, why string) *lockedRig {
	t.Helper()
	prev := i18n.Lang()
	i18n.SetLang(i18n.English)
	t.Cleanup(func() { i18n.SetLang(prev) })
	r := &lockedRig{scr: &fakeScreen{}, t0: time.Date(2026, 12, 20, 7, 30, 0, 0, time.UTC)}
	r.d = &dataLocked{looks: fakeLooks{}, lang: i18n.English, screen: r.scr, why: why,
		log: func(f string, a ...any) { r.logs = append(r.logs, fmt.Sprintf(f, a...)) },
		act: func(what string) error {
			r.acts = append(r.acts, what)
			return r.fail
		}}
	return r
}

func (r *lockedRig) at(d time.Duration) time.Time { return r.t0.Add(d) }

// page is a frame's body, "|" between nodes, a row's title in brackets
// where it is focused.
func page(f shell.Frame) string {
	var out []string
	for _, n := range f.Body {
		switch {
		case n.Kind == ui.KindItem && n.Focused:
			out = append(out, "["+n.Title+"]")
		case n.Kind == ui.KindItem:
			out = append(out, n.Title)
		default:
			out = append(out, n.Text)
		}
	}
	return strings.Join(out, "|")
}

// The reason is the first line of the file phone-datakeys left for the
// Shell's unit (datacrypt.Hold); an empty file has none, a missing one is
// an error and none.
func TestHeldWhyReadsPhoneDatakeysFile(t *testing.T) {
	run := t.TempDir()
	if err := datacrypt.Hold(run, map[string]string{"phone-display.service": shellWhy}, nil); err != nil {
		t.Fatal(err)
	}
	held := filepath.Join(datacrypt.HeldDir(run), "phone-display.service")
	if why, err := heldWhy(held); err != nil || why != shellWhy {
		t.Errorf("heldWhy: %q, %v; want %q", why, err, shellWhy)
	}
	for content, want := range map[string]string{"a: first\nb: second\n": "a: first", "  a: spaced \n": "a: spaced", "": "", "\n\n": ""} {
		if err := os.WriteFile(held, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if why, err := heldWhy(held); err != nil || why != want {
			t.Errorf("%q: %q, %v; want %q", content, why, err, want)
		}
	}
	if why, err := heldWhy(filepath.Join(run, "missing")); !errors.Is(err, fs.ErrNotExist) || why != "" {
		t.Errorf("missing: %q, %v", why, err)
	}
}

// phone-datakeys failed where the directory of the file it leaves for a
// unit it holds back is missing: every start of it that succeeds makes
// that directory, with a file in it or none.
func TestKeysFailedWithoutTheHeldDirectory(t *testing.T) {
	run := t.TempDir()
	held := filepath.Join(datacrypt.HeldDir(run), "phone-display.service")
	if !keysFailed(held) {
		t.Error("no held directory: not failed")
	}
	if err := datacrypt.Hold(run, nil, nil); err != nil {
		t.Fatal(err)
	}
	if keysFailed(held) {
		t.Error("nothing held back: failed")
	}
	if err := datacrypt.Hold(run, map[string]string{"phone-display.service": shellWhy}, nil); err != nil {
		t.Fatal(err)
	}
	if keysFailed(held) {
		t.Error("the Shell held back: failed")
	}
}

// How a unit failed, in systemd's words: its result, and its main
// process's exit status or signal (systemctl show's ExecMainCode,
// ExecMainStatus); a unit that never ran (a dependency failed) was not
// started; systemd saying nothing, nothing.
func TestFailedHowInSystemdsWords(t *testing.T) {
	for _, c := range []struct {
		result, code, status, want string
	}{
		{"exit-code", "1", "2", "exit-code, status 2"},
		{"exit-code", "1", "203", "exit-code, status 203"},
		{"signal", "2", "9", "signal, SIGKILL"},
		{"core-dump", "3", "11", "core-dump, SIGSEGV"},
		{"timeout", "2", "15", "timeout, SIGTERM"},
		{"signal", "2", "99", "signal, signal 99"},
		{"success", "0", "0", "not started"},
		{"resources", "0", "0", "resources"},
		{"", "", "", ""},
	} {
		p := map[string]string{"Result": c.result, "ExecMainCode": c.code, "ExecMainStatus": c.status}
		if got := failedHow(p); got != c.want {
			t.Errorf("%v: %q, want %q", p, got, c.want)
		}
	}
}

// Where phone-datakeys failed, the reason is that the data key program
// failed and how, or without how where systemd did not say, and the
// advice is to restart and, if it keeps happening, take the phone to
// service, not to erase it; the keys and the way out are the same.
func TestDataLockedWherePhoneDatakeysFailed(t *testing.T) {
	r := newLockedRig(t, "exit-code, status 2")
	r.d.failed = true
	r.d.begin(r.at(0), power.Supply{}, false)
	want := "The phone's data is locked, so the phone cannot start.|Reason: the data key program failed (exit-code, status 2)|" + failedAdvice +
		"|[Restart]|Power off|Emergency"
	if f := r.scr.last(t); page(f) != want || f.Title != "Data locked" || f.Body[1].Style != ui.StyleDim || f.Soft[1] != "Restart" {
		t.Errorf("page\n%q\nwant\n%q", page(f), want)
	}
	if got := strings.Join(r.logs, "|"); got != "data locked: phone-datakeys.service failed: exit-code, status 2" {
		t.Errorf("log %q", got)
	}
	r.d.key(r.at(time.Second), "power")
	if page(r.scr.last(t)) != "Restarting…" || strings.Join(r.acts, ",") != "reboot" {
		t.Errorf("power: %q, acts %v", page(r.scr.last(t)), r.acts)
	}

	r = newLockedRig(t, "")
	r.d.failed = true
	r.d.begin(r.at(0), power.Supply{}, false)
	if got := page(r.scr.last(t)); got != "The phone's data is locked, so the phone cannot start.|Reason: the data key program failed|"+failedAdvice+
		"|[Restart]|Power off|Emergency" {
		t.Errorf("page %q", got)
	}
	if got := strings.Join(r.logs, "|"); got != "data locked: phone-datakeys.service failed; systemd did not say how" {
		t.Errorf("log %q", got)
	}
}

// The screen says the data is locked, why and what to do, the Shell's
// page as any renderer draws one: the title, the text, Restart focused,
// Power off and Emergency; the status bar's clock and battery.
func TestDataLockedSaysWhyAndWhatToDo(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	r.d.begin(r.at(0), power.Supply{Level: 47, Charging: true, Source: power.USB}, true)
	f := r.scr.last(t)
	want := "The phone's data is locked, so the phone cannot start.|Reason: " + shellWhy + "|" + lockedAdvice + "|[Restart]|Power off|Emergency"
	if f.T != "frame" || f.Screen != "datalocked" || f.Title != "Data locked" || f.Theme != "light" || f.Lang != "en" || f.Idle != nil {
		t.Errorf("frame %+v", f)
	}
	if got := page(f); got != want {
		t.Errorf("page\n%q\nwant\n%q", got, want)
	}
	if f.Focus != 3 || f.Soft[1] != "Restart" || f.Body[1].Style != ui.StyleDim || f.Scroll.Frac != -1 {
		t.Errorf("focus %d, soft %q, reason's style %q, scroll %v", f.Focus, f.Soft, f.Body[1].Style, f.Scroll)
	}
	if f.Status.Time != "07:30" || f.Status.Battery != 47 || !f.Status.Charging || f.Status.BatteryUnknown {
		t.Errorf("status %+v", f.Status)
	}
	if strings.Join(r.scr.changes, ",") != "on" || len(r.acts) != 0 || strings.Join(r.logs, "|") != "data locked: "+shellWhy {
		t.Errorf("changes %v, acts %v, log %q", r.scr.changes, r.acts, r.logs)
	}
}

// A file without a reason, or none: the screen says so. Without a battery
// the status bar's has no level.
func TestDataLockedWithoutAReason(t *testing.T) {
	r := newLockedRig(t, "")
	r.d.begin(r.at(0), power.Supply{}, false)
	f := r.scr.last(t)
	if got := page(f); !strings.HasPrefix(got, "The phone's data is locked, so the phone cannot start.|Reason: not recorded|") {
		t.Errorf("page %q", got)
	}
	if !f.Status.BatteryUnknown || strings.Join(r.logs, "|") != "data locked; the reason was not recorded" {
		t.Errorf("status %+v, log %q", f.Status, r.logs)
	}
}

// The keys as rescue mode's screen takes them: up and down (the volume
// keys too) move, above Restart to the top of the page; OK or the power
// key chooses, at the top nothing; other keys do nothing. Restart
// restarts, Power off powers off; the screen says so and takes no more
// keys.
func TestDataLockedKeys(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	r.d.begin(r.at(0), power.Supply{}, false)
	focus := []string{r.scr.last(t).Soft[1]}
	for _, k := range []string{"down", "down", "voldown", "volup", "up", "up", "enter", "power", "esc", "f2", "voldown"} {
		r.d.key(r.at(time.Second), k)
		f := r.scr.last(t)
		if f.Soft[1] == "" && f.Focus != -1 || f.Soft[1] != "" && f.Body[f.Focus].Title != f.Soft[1] {
			t.Errorf("after %s: focus %d, soft %q", k, f.Focus, f.Soft)
		}
		focus = append(focus, f.Soft[1])
	}
	want := "Restart,Power off,Emergency,Emergency,Power off,Restart,,,,,,Restart"
	if got := strings.Join(focus, ","); got != want || len(r.acts) != 0 || r.d.focused() != actReboot {
		t.Errorf("focus %s, want %s; acts %v", got, want, r.acts)
	}
	r.d.key(r.at(2*time.Second), "power")
	if page(r.scr.last(t)) != "Restarting…" || strings.Join(r.acts, ",") != "reboot" || r.d.leaving != actReboot {
		t.Errorf("power: %q, acts %v, leaving %q", page(r.scr.last(t)), r.acts, r.d.leaving)
	}
	n := len(r.scr.frames)
	r.d.key(r.at(3*time.Second), "down")
	r.d.key(r.at(3*time.Second), "enter")
	if len(r.scr.frames) != n || len(r.acts) != 1 {
		t.Errorf("keys taken while restarting: %d frames more, acts %v", len(r.scr.frames)-n, r.acts)
	}

	r = newLockedRig(t, shellWhy)
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.key(r.at(time.Second), "voldown")
	r.d.key(r.at(time.Second), "enter")
	if page(r.scr.last(t)) != "Powering off…" || strings.Join(r.acts, ",") != "poweroff" || strings.Join(r.logs, "|") != "data locked: "+shellWhy+"|poweroff" {
		t.Errorf("power off: %q, acts %v, log %q", page(r.scr.last(t)), r.acts, r.logs)
	}
}

// A restart that fails (systemctl) is said in the log; the screen is as
// it was, and the next press tries again.
func TestDataLockedTriesAgainAfterAFailure(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	r.d.begin(r.at(0), power.Supply{}, false)
	r.fail = errors.New("exit status 1")
	r.d.key(r.at(time.Second), "power")
	if f := r.scr.last(t); f.Soft[1] != "Restart" || r.d.leaving != "" || !strings.Contains(strings.Join(r.logs, "|"), "|reboot: exit status 1") {
		t.Errorf("after the failure: %q, leaving %q, log %q", page(f), r.d.leaving, r.logs)
	}
	r.fail = nil
	r.d.key(r.at(2*time.Second), "power")
	if strings.Join(r.acts, ",") != "reboot,reboot" || r.d.leaving != actReboot {
		t.Errorf("acts %v, leaving %q", r.acts, r.d.leaving)
	}
}

// The screen goes off lockedScreenTime after the last key and draws
// nothing while off; a key lights it and does nothing else, not even the
// power key on Restart. Restarting, it stays on.
func TestDataLockedScreenGoesOffAndAKeyLightsIt(t *testing.T) {
	r := newLockedRig(t, shellWhy)
	r.d.begin(r.at(0), power.Supply{}, false)
	r.d.key(r.at(10*time.Second), "down")
	r.d.tick(r.at(10*time.Second+lockedScreenTime-time.Second), power.Supply{Level: 30}, true)
	if !r.d.on || r.scr.last(t).Status.Battery != 30 || r.scr.last(t).Status.Time != "07:31" {
		t.Fatalf("before the time: on %v, status %+v", r.d.on, r.scr.last(t).Status)
	}
	r.d.tick(r.at(10*time.Second+lockedScreenTime), power.Supply{}, false)
	n := len(r.scr.frames)
	r.d.tick(r.at(10*time.Minute), power.Supply{}, false)
	if r.d.on || strings.Join(r.scr.changes, ",") != "on,off" || len(r.scr.frames) != n {
		t.Fatalf("after the time: on %v, changes %v, %d frames more", r.d.on, r.scr.changes, len(r.scr.frames)-n)
	}
	r.d.key(r.at(10*time.Minute), "enter")
	if !r.d.on || strings.Join(r.scr.changes, ",") != "on,off,on" || len(r.acts) != 0 || r.scr.last(t).Soft[1] != "Power off" {
		t.Fatalf("a key on the dark screen: on %v, changes %v, acts %v, soft %q", r.d.on, r.scr.changes, r.acts, r.scr.last(t).Soft)
	}
	r.d.key(r.at(10*time.Minute), "enter")
	r.d.tick(r.at(time.Hour), power.Supply{}, false)
	if !r.d.on || page(r.scr.last(t)) != "Powering off…" || strings.Join(r.acts, ",") != "poweroff" {
		t.Errorf("powering off: on %v, %q, acts %v", r.d.on, page(r.scr.last(t)), r.acts)
	}
}

// Every word of the screen is translated (zh-Hans, the default, zh-Hant,
// es): none is the English.
func TestDataLockedIsTranslated(t *testing.T) {
	en := newLockedRig(t, shellWhy)
	words := func(r *lockedRig) []string {
		r.d.begin(r.at(0), power.Supply{}, false)
		out := []string{r.scr.last(t).Title}
		for _, n := range r.scr.last(t).Body {
			out = append(out, n.Text+n.Title)
		}
		r.d.key(r.at(time.Second), "power")
		r.d.leaving = actPoweroff
		return append(out, page(r.d.frame(r.at(time.Second))), page(r.scr.last(t)))
	}
	english := words(en)
	for _, lang := range []string{i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
		r := newLockedRig(t, shellWhy)
		i18n.SetLang(lang)
		for i, w := range words(r) {
			if w == english[i] || w == "" {
				t.Errorf("%s: %q not translated", lang, english[i])
			}
		}
	}
	r := newLockedRig(t, shellWhy)
	i18n.SetLang(i18n.SimplifiedChinese)
	r.d.begin(r.at(0), power.Supply{}, false)
	if f := r.scr.last(t); f.Title != "\u6570\u636e\u5df2\u9501\u5b9a" || f.Body[1].Text != "\u539f\u56e0\uff1a"+shellWhy || f.Soft[1] != "\u91cd\u542f" {
		t.Errorf("zh-Hans: %q, %q, %q", f.Title, f.Body[1].Text, f.Soft[1])
	}

	// phone-datakeys failed: the reason, with systemd's words and without,
	// and its own advice.
	failed := func(lang, how string) (string, string) {
		r := newLockedRig(t, how)
		i18n.SetLang(lang)
		r.d.failed = true
		r.d.begin(r.at(0), power.Supply{}, false)
		f := r.scr.last(t)
		return f.Body[1].Text, f.Body[2].Text
	}
	for _, how := range []string{"exit-code, status 2", ""} {
		english, _ := failed(i18n.English, how)
		for _, lang := range []string{i18n.SimplifiedChinese, i18n.TraditionalChinese, i18n.Spanish} {
			got, advice := failed(lang, how)
			if got == english || !strings.Contains(got, how) {
				t.Errorf("%s: %q not translated: %q", lang, english, got)
			}
			if advice == failedAdvice || advice == "" {
				t.Errorf("%s: %q not translated: %q", lang, failedAdvice, advice)
			}
		}
	}
	got, advice := failed(i18n.SimplifiedChinese, "exit-code, status 2")
	if got != "\u539f\u56e0\uff1a\u6570\u636e\u5bc6\u94a5\u7a0b\u5e8f\u8fd0\u884c\u5931\u8d25\uff08exit-code, status 2\uff09" ||
		advice != "\u8bf7\u91cd\u542f\u624b\u673a\u3002\u5982\u679c\u4e00\u76f4\u8fd9\u6837\uff0c\u8bf7\u628a\u624b\u673a\u9001\u4fee\u3002" {
		t.Errorf("zh-Hans: %q, %q", got, advice)
	}
}

// phone-charger --data-locked on the renderer: no charger mode, no keys
// message (the power key's press is not asked for, and one sent chooses
// nothing); the page, the reason read from the file; the keys move the
// focus and the power key restarts. The status file says so.
func TestRunShowsTheDataLockedScreen(t *testing.T) {
	held := filepath.Join(t.TempDir(), "phone-display.service")
	if err := os.WriteFile(held, []byte(shellWhy+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runCharger(t, "locked", "", charging64, "--data-locked", held)
	if !strings.Contains(r.log, "phone-charger: data locked: "+shellWhy+"\n") || !strings.Contains(r.log, "dry run: would reboot") ||
		strings.Contains(r.log, "charger mode's screen") || r.keys != "" {
		t.Errorf("keys %q, log:\n%s", r.keys, r.log)
	}
	if len(r.frames) < 6 {
		t.Fatalf("%d frames: %v", len(r.frames), r.frames)
	}
	first := r.frames[0]
	st := first["status"].(map[string]any)
	if first["title"] != "Data locked" || first["screen"] != "datalocked" || first["theme"] != "amber" || st["battery"] != 64.0 || st["charging"] != true {
		t.Errorf("first frame %v", first)
	}
	if b := first["body"].([]any); len(b) != 6 || b[1].(map[string]any)["text"] != "Reason: "+shellWhy {
		t.Errorf("body %v", first["body"])
	}
	var seen []string
	for _, f := range r.frames {
		s := fmt.Sprint(f["soft"].([]any)[1])
		if b := f["body"].([]any); len(b) == 1 {
			s = fmt.Sprint(b[0].(map[string]any)["text"])
		}
		if len(seen) == 0 || seen[len(seen)-1] != s {
			seen = append(seen, s)
		}
	}
	if got, want := strings.Join(seen, ","), "Restart,Power off,Restart,,Restart,Restarting…"; got != want {
		t.Errorf("focus %s, want %s", got, want)
	}
	if r.status["look"] != "datalocked" || r.status["why"] != shellWhy || r.status["leaving"] != "reboot" || r.status["focus"] != "reboot" ||
		r.status["screen"] != "on" || r.status["page"] != "" || r.status["tel"] != false || fmt.Sprint(r.status["numbers"]) != "[112 911]" {
		t.Errorf("status %v", r.status)
	}
}

// phone-charger --data-moving on the renderer: no charger mode, no keys
// message; the move's screen with how far it is, from phone-datakeys'
// file, said in the log and the status file. With --data-locked too it
// does not start.
func TestRunShowsTheDataMovingScreen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "moving")
	if err := os.WriteFile(file, []byte("moved=2\nof=7\nnow=media\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runCharger(t, "locked-look", "", charging64, "--data-moving", file)
	if !strings.Contains(r.log, "phone-charger: data moving into encryption: 2 of 7 folders\n") || strings.Contains(r.log, "charger mode's screen") ||
		strings.Contains(r.log, "data locked") || r.keys != "" {
		t.Errorf("keys %q, log:\n%s", r.keys, r.log)
	}
	if len(r.frames) != 1 {
		t.Fatalf("%d frames: %v", len(r.frames), r.frames)
	}
	f := r.frames[0]
	if b := f["body"].([]any); f["screen"] != "datamoving" || f["title"] != "Encrypting the data" || f["theme"] != "amber" || len(b) != 2 ||
		b[0].(map[string]any)["text"] != "Moving your data into encryption: 2 of 7 folders" {
		t.Errorf("frame %v", f)
	}
	if r.status["look"] != "datamoving" || r.status["moved"] != 2.0 || r.status["of"] != 7.0 || r.status["screen"] != "on" {
		t.Errorf("status %v", r.status)
	}
	var log bytes.Buffer
	if code := run([]string{"--data-locked", file, "--data-moving", file}, &log, t.TempDir()); code != 2 {
		t.Errorf("both: exit %d\n%s", code, log.String())
	}
}

// The file missing: the screen comes up all the same, saying the reason
// was not recorded.
func TestRunDataLockedWithoutTheFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "phone-display.service")
	r := runCharger(t, "locked-look", "", charging64, "--data-locked", missing)
	if !strings.Contains(r.log, "phone-charger: open "+missing+": no such file or directory\n") ||
		!strings.Contains(r.log, "data locked; the reason was not recorded") {
		t.Errorf("log:\n%s", r.log)
	}
	if len(r.frames) != 1 || r.frames[0]["body"].([]any)[1].(map[string]any)["text"] != "Reason: not recorded" || r.status["why"] != "" {
		t.Errorf("frames %v, status %v", r.frames, r.status)
	}
}

// phone-datakeys failed (phone-datalocked.service's condition: no held
// directory): phone-charger --data-locked asks systemd how its unit
// failed, says that the data key program failed and how, and works as
// where the Shell was held back; the status file says failed. systemd not
// answering, the screen comes up all the same, without how. Before, it
// said the reason was not recorded.
func TestRunSaysPhoneDatakeysFailed(t *testing.T) {
	var asked []string
	answer := map[string]string{"Result": "exit-code", "ExecMainCode": "1", "ExecMainStatus": "2"}
	var refuse error
	saved := showUnit
	showUnit = func(unit string, props ...string) (map[string]string, error) {
		asked = append(asked, unit+" "+strings.Join(props, ","))
		return answer, refuse
	}
	t.Cleanup(func() { showUnit = saved })
	held := filepath.Join(datacrypt.HeldDir(t.TempDir()), "phone-display.service")

	r := runCharger(t, "locked", "", charging64, "--data-locked", held)
	if strings.Join(asked, "|") != "phone-datakeys.service Result,ExecMainCode,ExecMainStatus" {
		t.Errorf("asked systemd %q", asked)
	}
	if !strings.Contains(r.log, "phone-charger: data locked: phone-datakeys.service failed: exit-code, status 2\n") ||
		!strings.Contains(r.log, "dry run: would reboot") || strings.Contains(r.log, "no such file") {
		t.Errorf("log:\n%s", r.log)
	}
	if len(r.frames) == 0 || r.frames[0]["title"] != "Data locked" ||
		r.frames[0]["body"].([]any)[1].(map[string]any)["text"] != "Reason: the data key program failed (exit-code, status 2)" ||
		r.frames[0]["body"].([]any)[2].(map[string]any)["text"] != failedAdvice {
		t.Fatalf("frames %v", r.frames)
	}
	if r.status["look"] != "datalocked" || r.status["failed"] != true || r.status["why"] != "exit-code, status 2" || r.status["leaving"] != "reboot" {
		t.Errorf("status %v", r.status)
	}

	asked, refuse = nil, errors.New("systemctl show phone-datakeys.service: exit status 1")
	r = runCharger(t, "locked-look", "", charging64, "--data-locked", held)
	if len(asked) != 1 || !strings.Contains(r.log, "phone-charger: systemctl show phone-datakeys.service: exit status 1\n") ||
		!strings.Contains(r.log, "data locked: phone-datakeys.service failed; systemd did not say how") {
		t.Errorf("asked %q, log:\n%s", asked, r.log)
	}
	if len(r.frames) != 1 || r.frames[0]["body"].([]any)[1].(map[string]any)["text"] != "Reason: the data key program failed" ||
		r.status["failed"] != true || r.status["why"] != "" {
		t.Errorf("frames %v, status %v", r.frames, r.status)
	}
}
