package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/ui"
)

// buildCalendar builds the calendar app (apps/calendar) from its sources
// with kario build, into a directory of its own.
func buildCalendar(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	kario := filepath.Join(tmp, "kario")
	if out, err := exec.Command("go", "build", "-o", kario, "github.com/kario-os/kario/cmd/kario").CombinedOutput(); err != nil {
		t.Fatalf("go build cmd/kario: %v\n%s", err, out)
	}
	out := filepath.Join(tmp, "calendar")
	if msg, err := exec.Command(kario, "build", "-q", "-o", out, filepath.Join("..", "apps", "calendar")).CombinedOutput(); err != nil {
		t.Fatalf("kario build apps/calendar: %v\n%s", err, msg)
	}
	return out
}

// calendarRig is the hostile-app rig with the system's calendar app, built
// from built (buildCalendar), under kario-jsrt with its fsyncs held while
// the test holds the writes (storeRig).
func calendarRig(t *testing.T, built string) *hostileRig {
	t.Helper()
	r := storeRig(t, map[string]string{appCalendar: `,"runtime":"js","permissions":["notifications"]`})
	dir := r.app(appCalendar).M.dir
	if out, err := exec.Command("cp", "-r", filepath.Join(built, jsrt.DefaultMain), filepath.Join(built, "locale"), dir).CombinedOutput(); err != nil {
		t.Fatalf("copy the calendar: %v\n%s", err, out)
	}
	return r
}

const climbUID = "climb@kario"

// calendarHas: the calendar's storage file holds the imported event.
func (r *hostileRig) calendarHas() bool {
	raw, err := os.ReadFile(filepath.Join(r.state, "apps", appCalendar, jsrt.StorageFile))
	return err == nil && strings.Contains(string(raw), climbUID)
}

// calendarImported moves an event from an old phone: its .ics in Files,
// imported by the calendar app (on disk), the import the one to undo.
func (r *hostileRig) calendarImported() *App {
	t := r.t
	t.Helper()
	c := r.c
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:" + climbUID + "\r\nDTSTART;TZID=Asia/Shanghai:20261121T080000\r\n" +
		"DTEND;TZID=Asia/Shanghai:20261121T120000\r\nSUMMARY:climb\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	f, err := c.files.add("Calendar 2026-11-28.ics", []byte(ics), c.now())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ImportCalendar(f.ID); err != nil {
		t.Fatal(err)
	}
	if !r.until(30*time.Second, r.calendarHas) {
		t.Fatalf("the calendar did not import the file; log:\n%s", r.shellLog())
	}
	c.sw.loaded = true
	c.sw.last = &switchRecord{At: c.now().Unix(), Ended: ui.SwitchEndedDone, Added: map[string]int{ui.SwitchCalendar: 1}, Files: []string{f.ID}, Calendar: f.ID}
	return r.app(appCalendar)
}

// undo starts switch.undo; the returned function says whether it answered
// and with what.
func (r *hostileRig) undo() func() (bool, error) {
	answered := false
	var got error
	r.c.switchUndo(func(err error) { answered, got = true, err })
	return func() (bool, error) { return answered, got }
}

// kill ends the calendar with SIGKILL, as appstop does, and waits for the
// Shell to take its exit in.
func (r *hostileRig) kill(a *App) {
	r.t.Helper()
	if err := r.c.KillApp(appCalendar); err != nil {
		r.t.Fatal(err)
	}
	if !r.until(10*time.Second, func() bool { return !a.running }) {
		r.t.Fatal("the calendar outlived SIGKILL")
	}
}

// Undoing a move from an old phone takes the imported events out of the
// calendar app, which keeps them in its storage and writes it in the
// background. Undone (switch.undo answered, the import undone) is said
// only once the calendar has the undo on disk, so the calendar killed right
// after it (low memory, a crash, the selftest's appstop) still has the
// events out; killed before, the undo is asked for again when it next
// starts. The old Shell said it at once, and a calendar killed then read
// the events back.
func TestSwitchUndoCalendarOnDisk(t *testing.T) {
	jsrtBin(t)
	built := buildCalendar(t)
	t.Run("slow flash", func(t *testing.T) {
		r := calendarRig(t, built)
		a := r.calendarImported()
		r.holdWrites()
		answered := r.undo()
		r.until(time.Second, func() bool { done, _ := answered(); return done })
		if done, _ := answered(); done && r.calendarHas() {
			t.Fatal("switch.undo answered while the calendar's write of the undo was still under way")
		}
		r.releaseWrites()
		if !r.until(15*time.Second, func() bool { done, _ := answered(); return done }) {
			t.Fatal("switch.undo did not answer")
		}
		if _, err := answered(); err != nil || !r.c.switchState().Last.Undone {
			t.Fatalf("undo: %v, %+v", err, r.c.switchState().Last)
		}
		if r.calendarHas() {
			t.Fatal("undone, and the calendar's storage still has the event")
		}
		r.kill(a)
		r.launch(appCalendar)
		r.pump(time.Second)
		if r.calendarHas() {
			t.Fatal("the calendar killed after the undo has the event again")
		}
	})
	t.Run("killed before the write", func(t *testing.T) {
		r := calendarRig(t, built)
		a := r.calendarImported()
		r.holdWrites()
		answered := r.undo()
		if !r.until(15*time.Second, func() bool { done, _ := answered(); return done }) {
			t.Fatal("switch.undo did not answer")
		}
		logged := func() bool {
			raw, _ := os.ReadFile(filepath.Join(r.runDir, appCalendar+".log"))
			return strings.Contains(string(raw), "undo of import")
		}
		if !r.until(10*time.Second, logged) {
			t.Fatal("the calendar did not take the undo")
		}
		r.kill(a)
		r.releaseWrites()
		if !r.calendarHas() {
			t.Fatal("the held write of the undo got to the disk")
		}
		r.launch(appCalendar)
		if !r.until(10*time.Second, func() bool { return !r.calendarHas() }) {
			t.Fatalf("the calendar started again after the undo still has the event; log:\n%s", r.shellLog())
		}
	})
}
