package shell

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// recordApp gives the app a record of every kind removeApp forgets, each
// saved where the next Shell reads it.
func recordApp(t *testing.T, c *Core, id string) {
	t.Helper()
	c.broker.perms[id] = map[string]string{ui.PermCamera: "granted"}
	c.broker.perms[id+"/m.example.com"] = map[string]string{ui.PermLocation: "granted"}
	c.broker.save()
	c.broker.usage[id] = map[string]*permUse{ui.PermCamera: {Last: c.now().UnixMilli(), Count: 1}}
	c.broker.saveUsage()
	c.jobs = append(c.jobs, &job{App: id, ID: "sync", Every: 60, Next: c.now().Add(time.Hour)})
	c.saveJobs()
	if !c.jobsW.flush(raceScale*time.Minute) || !c.broker.usageW.flush(raceScale*time.Minute) {
		t.Fatal("the jobs or the permissions' use still being written")
	}
	if _, err := c.alarms.set(id, ui.Alarm{Time: "07:00", On: true}, c.now()); err != nil {
		t.Fatal(err)
	}
	c.sched.list = append(c.sched.list, &schedEntry{App: id, ScheduledNotif: ui.ScheduledNotif{ID: "r", Title: "Take the bins out"},
		Due: c.now().Add(24 * time.Hour).Format(ui.ScheduledAtLayout)})
	c.sched.save()
	c.media.items = append(c.media.items, &mediaItem{ID: fmt.Sprintf("p%d", 9000+len(c.media.items)), Name: "handed.png", W: 1, H: 1, Grants: []string{id}})
	c.media.save()
	c.files.Grants[id] = map[string]bool{"f1": true}
	c.files.save()
	c.settings.SMSApp = id
	c.settings.BgDataOff = setFlag(c.settings.BgDataOff, id, true)
	c.saveSettings()
	c.prefs.Values[id] = map[string]any{"sound": false}
	c.prefs.Widgets[id] = "a line"
	c.savePrefs()
	if c.keep.use == nil {
		c.keep.use = map[string][]keepUse{}
	}
	c.keep.use[id] = []keepUse{{At: c.now(), Kind: keepOwn}}
	c.keepaliveSave()
	c.vpn.st.Apps, c.vpn.st.Chosen = ui.VPNAppsExcept, append(c.vpn.st.Chosen, id)
	if err := c.vpn.save(); err != nil {
		t.Fatal(err)
	}
}

// recordsOf lists the records that name the app, of the kinds recordApp
// gives.
func recordsOf(c *Core, id string) []string {
	var out []string
	of := func(key string) bool { return key == id || strings.HasPrefix(key, id+"/") }
	for key := range c.broker.perms {
		if of(key) {
			out = append(out, "permissions of "+key)
		}
	}
	for key := range c.broker.usage {
		if of(key) {
			out = append(out, "use of "+key)
		}
	}
	for _, j := range c.jobs {
		if j.App == id {
			out = append(out, "job "+j.ID)
		}
	}
	for _, e := range c.alarms.list {
		if e.App == id {
			out = append(out, "alarm "+e.ID)
		}
	}
	for _, e := range c.sched.list {
		if e.App == id {
			out = append(out, "reminder "+e.ID)
		}
	}
	for _, it := range c.media.items {
		if slices.Contains(it.Grants, id) {
			out = append(out, "photo "+it.ID)
		}
	}
	for key := range c.files.Grants {
		if of(key) {
			out = append(out, "files of "+key)
		}
	}
	if c.settings.SMSApp == id {
		out = append(out, "the sms role")
	}
	if c.settings.BgDataOff[id] {
		out = append(out, "background data off")
	}
	if _, ok := c.prefs.Values[id]; ok {
		out = append(out, "settings")
	}
	if _, ok := c.prefs.Widgets[id]; ok {
		out = append(out, "standby line")
	}
	if _, ok := c.keep.use[id]; ok {
		out = append(out, "own connection")
	}
	if slices.Contains(c.vpn.st.Chosen, id) {
		out = append(out, "left out of the VPN")
	}
	return out
}

func (ph *cutPhone) apps() string { return filepath.Join(ph.state(), "apps") }
func (ph *cutPhone) web() string  { return filepath.Join(ph.state(), "web") }

// leftOf lists what packages/, apps/ and web/ hold of the app.
func (ph *cutPhone) leftOf(id string) map[string][]string {
	out := map[string][]string{}
	for _, dir := range []string{ph.packages(), ph.apps(), ph.web()} {
		if names := entries(dir, id); len(names) > 0 {
			out[filepath.Base(dir)] = names
		}
	}
	return out
}

// logLines counts the lines of logs holding every one of parts.
func logLines(logs string, parts ...string) int {
	n := 0
	for _, l := range strings.Split(logs, "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(l, p) }) {
			n++
		}
	}
	return n
}

// entries lists what dir holds of the app: its own name or one beginning
// with it.
func entries(dir, id string) []string {
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		if e.Name() == id || strings.HasPrefix(e.Name(), id+".") {
			out = append(out, e.Name())
		}
	}
	return out
}

// holder is the directory in dir holding the app's code or data, "" if
// none.
func holder(dir, id string) string {
	if names := entries(dir, id); len(names) == 1 {
		return filepath.Join(dir, names[0])
	}
	return ""
}

// uninstall uninstalls the app on a Shell started on the phone's state,
// first giving it records of every kind, the power going after the
// uninstall's n-th step (removeStep; 0: never): nothing after it runs. It
// returns the steps taken.
func (ph *cutPhone) uninstall(n int) (steps []string) {
	t := ph.t
	t.Helper()
	c, _ := ph.start(false)
	recordApp(t, c, cutID)
	saved := removeStep
	defer func() { removeStep = saved }()
	removeStep = func(step string) {
		steps = append(steps, step)
		if len(steps) == n {
			panic(powerCut{})
		}
	}
	defer func() {
		if r := recover(); r != nil && r != (powerCut{}) {
			panic(r)
		}
	}()
	a := c.appByID(cutID)
	if a == nil {
		t.Fatalf("%s is not installed", cutID)
	}
	c.removeHere(a)
	return steps
}

// An uninstall cut short by a power cut (or a crash of the Shell) after
// any of its steps, or halfway through removing the code or the data:
// after the next start nothing is left of the app, its code, its data or
// its records (a permission it was granted among them), the log has a line
// for each directory it left, and the same app installed again starts from
// nothing. Before, the code was removed in place, then the data, then the
// records: cut halfway through the code the app stayed in the list and
// failed verification, cut after the code its data and records stayed and
// a later install of the same id took them over.
func TestUninstallCutShortLeavesNoTrace(t *testing.T) {
	ph := newCutPhone(t)
	ph.install(ph.pkg("1.0"), 0)
	steps := ph.uninstall(0)
	if len(steps) == 0 {
		t.Fatal("no steps")
	}
	var cases []cutCase
	for n, step := range steps {
		cases = append(cases, cutCase{name: "after " + step, n: n + 1})
	}
	// codeLeft, dataLeft: the last step after which the code, the data,
	// is still on the disk; the step after it removes it.
	codeLeft, dataLeft := 0, 0
	run := func(t *testing.T, cc cutCase) {
		ph := newCutPhone(t)
		ph.install(ph.pkg("1.0"), 0)
		data, cookies := filepath.Join(ph.apps(), cutID, "notes"), filepath.Join(ph.web(), cutID, "data", "cookies")
		for _, file := range []string{data, cookies} {
			_ = os.MkdirAll(filepath.Dir(file), 0o700)
			if err := os.WriteFile(file, []byte("the old app's"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ph.uninstall(cc.n)
		if cc.damage != nil {
			cc.damage(ph)
		} else {
			if holder(ph.packages(), cutID) != "" {
				codeLeft = max(codeLeft, cc.n)
			}
			if holder(ph.apps(), cutID) != "" {
				dataLeft = max(dataLeft, cc.n)
			}
		}
		left := ph.leftOf(cutID)
		c, logs := ph.start(false)
		if a := c.appByID(cutID); a != nil {
			t.Errorf("%s is among the apps (verified: %v)", cutID, c.verifyInstalled(a))
		}
		if names := ph.leftOf(cutID); len(names) != 0 {
			t.Errorf("left of the app: %v (before the start: %v)", names, left)
		}
		if r := recordsOf(c, cutID); len(r) != 0 {
			t.Errorf("records left: %v", r)
		}
		for dir, names := range left {
			for _, name := range names {
				if n := logLines(logs.String(), dir+": ", " "+name+","); n != 1 {
					t.Errorf("%s/%s in %d lines of the log, want 1:\n%s", dir, name, n, logs)
				}
			}
		}
		ph.install(ph.pkg("2.0"), 0)
		c, _ = ph.start(false)
		if a := c.appByID(cutID); a == nil || readInstallRecord(a.M.dir).Version != "2.0" {
			t.Fatalf("installed again: %v", a != nil)
		}
		for _, file := range []string{data, cookies} {
			if _, err := os.Stat(file); err == nil {
				t.Errorf("installed again, it has the old app's %s", filepath.Base(file))
			}
		}
		if r := recordsOf(c, cutID); len(r) != 0 {
			t.Errorf("installed again, it has the old app's records: %v", r)
		}
	}
	for _, cc := range cases {
		t.Run(cc.name, func(t *testing.T) { run(t, cc) })
	}
	t.Run("not cut", func(t *testing.T) { run(t, cutCase{}) })
	for _, cc := range []cutCase{
		{name: "removing the code cut short", n: codeLeft, damage: func(ph *cutPhone) { halve(ph.t, holder(ph.packages(), cutID)) }},
		{name: "removing the data cut short", n: dataLeft, damage: func(ph *cutPhone) { halve(ph.t, holder(ph.apps(), cutID)) }},
	} {
		t.Run(cc.name, func(t *testing.T) { run(t, cc) })
	}
}

// At start, what uninstalls cut short left is removed, one line in the log
// each: in packages/ the code and in apps/ and web/ the data moved away,
// and the data still in place of an app whose code was moved away; the
// records of the apps neither installed nor in the system image are
// forgotten. A version an update replaced, left beside the code moved
// away, goes too and does not come back. An installed app with such a
// leftover of its own keeps its code, data and records; so do the system's
// apps, one this machine leaves out too. Directories of other names, and
// files and links of these names, stay as they are.
func TestUninstallLeftoversAtStart(t *testing.T) {
	ph := newCutPhone(t)
	needs := filepath.Join(ph.root, "apps", "needs")
	_ = os.MkdirAll(needs, 0o755)
	if err := os.WriteFile(filepath.Join(needs, "manifest.json"), []byte(`{"id": "com.test.needs", "name": "Needs", "exec": "true", "requires": ["kario-no-such-program"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ph.install(ph.pkg("1.0"), 0)
	const left, stale = "com.example.left", "com.example.stale"
	c, _ := ph.start(false)
	kept := map[string][]string{}
	for _, id := range []string{cutID, "com.test.sys", "com.test.needs", left, stale} {
		recordApp(t, c, id)
	}
	for _, id := range []string{cutID, "com.test.sys", "com.test.needs"} {
		kept[id] = recordsOf(c, id)
		slices.Sort(kept[id])
	}
	mk := func(dir, name string) {
		_ = os.MkdirAll(filepath.Join(dir, name), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name, "mark"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dataDirs := []string{ph.apps(), ph.web()}
	for _, dir := range dataDirs {
		mk(dir, cutID)
		mk(dir, "com.test.sys")
	}
	removed := map[string][]string{
		ph.packages(): {cutID + ".gone-3", left + ".old-4", left + ".gone-5"},
		ph.apps():     {cutID + ".gone-3", "com.example.x.gone-7", left},
		ph.web():      {cutID + ".gone-3", left},
	}
	others := []string{"com.example.h.gone-x", "com.example.h.gone-", "com.example.h.gone-1.tmp", "Com.Example.h.gone-1",
		"notes.gone-1", ".com.example.h.gone-1", "com.example.h.gone-99999999999999999999999", "com.example.h.goner-1"}
	elsewhere := t.TempDir()
	for _, dir := range append([]string{ph.packages()}, dataDirs...) {
		for _, name := range append(removed[dir], others...) {
			mk(dir, name)
		}
		if err := os.WriteFile(filepath.Join(dir, "com.example.f.gone-1"), []byte("a file"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(dir, "com.example.g.gone-2")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"com.example.h.old-1", "com.example.h.new-1"} {
		mk(ph.apps(), name)
	}
	c, logs := ph.start(false)
	if n := logLines(logs.String(), ": removed "); n != 8 {
		t.Errorf("%d lines of removals in the log, want 8:\n%s", n, logs)
	}
	if _, err := os.Lstat(filepath.Join(ph.packages(), left)); err == nil || c.appByID(left) != nil {
		t.Errorf("%s is back", left)
	}
	for _, dir := range append([]string{ph.packages()}, dataDirs...) {
		for _, name := range removed[dir] {
			if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
				t.Errorf("%s/%s is still there", filepath.Base(dir), name)
			}
			if n := logLines(logs.String(), filepath.Base(dir)+": ", " "+name+","); n != 1 {
				t.Errorf("%s/%s in %d lines of the log, want 1:\n%s", filepath.Base(dir), name, n, logs)
			}
		}
		for _, name := range append(others, "com.example.f.gone-1", "com.example.g.gone-2") {
			if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
				t.Errorf("%s/%s: %v", filepath.Base(dir), name, err)
			}
			if strings.Contains(logs.String(), " "+name) {
				t.Errorf("%s in the log", name)
			}
		}
	}
	for _, name := range []string{"com.example.h.old-1", "com.example.h.new-1", cutID, "com.test.sys"} {
		if raw, _ := os.ReadFile(filepath.Join(ph.apps(), name, "mark")); string(raw) != name {
			t.Errorf("apps/%s: %q", name, raw)
		}
	}
	for _, name := range []string{cutID, "com.test.sys"} {
		if raw, _ := os.ReadFile(filepath.Join(ph.web(), name, "mark")); string(raw) != name {
			t.Errorf("web/%s: %q", name, raw)
		}
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Errorf("the link's target: %v", err)
	}
	if a := c.appByID(cutID); a == nil || c.verifyInstalled(a) != nil {
		t.Errorf("%s: installed: %v", cutID, a != nil)
	}
	for id, want := range kept {
		r := recordsOf(c, id)
		if slices.Sort(r); len(want) < 13 || !slices.Equal(r, want) {
			t.Errorf("%s kept %v, want %v", id, r, want)
		}
	}
	for _, id := range []string{left, stale} {
		if r := recordsOf(c, id); len(r) != 0 {
			t.Errorf("%s: records left: %v", id, r)
		}
		if n := strings.Count(logs.String(), fmt.Sprintf("uninstalled: %s:", id)); n != 1 {
			t.Errorf("%s in %d lines of the log, want 1", id, n)
		}
	}
}

// An uninstall removes what it moved away only once the jobs it forgot are
// on the disk, as the other records are: the jobs are written off the
// loop, and the app installed again under its id, queued behind it, must
// not find the old one's jobs there after a power cut.
func TestUninstallRemovesOnceItsJobsAreForgottenOnTheDisk(t *testing.T) {
	ph := newCutPhone(t)
	ph.install(ph.pkg("1.0"), 0)
	c, _ := ph.start(false)
	c.jobs = append(c.jobs, &job{App: cutID, ID: "sync", Every: 60, Next: c.now().Add(time.Hour)})
	c.saveJobs()
	if !c.jobsW.flush(raceScale * time.Minute) {
		t.Fatal("the jobs still being written")
	}
	var written atomic.Bool
	saved := writeJobs
	writeJobs = func(path string, raw []byte, perm fs.FileMode) error {
		time.Sleep(200 * time.Millisecond)
		defer written.Store(true)
		return saved(path, raw, perm)
	}
	t.Cleanup(func() { writeJobs = saved })
	savedStep := removeStep
	t.Cleanup(func() { removeStep = savedStep })
	var steps []string
	removeStep = func(step string) {
		if step == "forgotten" && !written.Load() {
			t.Error("the records forgotten before the jobs were on the disk")
		}
		steps = append(steps, step)
	}
	c.removeHere(c.appByID(cutID))
	if !slices.Contains(steps, "forgotten") || c.appByID(cutID) != nil {
		t.Fatalf("not uninstalled: %v", steps)
	}
	var st jobState
	if _, err := statefile.ReadJSON(c.jobsPath(), &st); err != nil || slices.ContainsFunc(st.Jobs, func(j *job) bool { return j.App == cutID }) {
		t.Fatalf("on the disk after the uninstall: %+v, %v", st.Jobs, err)
	}
}

// So it does once the use of the app's grants is forgotten on the disk:
// that record is written off the loop too, and a write still to come must
// not leave the old app's uses there for the one installed again.
func TestUninstallRemovesOnceItsUsesAreForgottenOnTheDisk(t *testing.T) {
	ph := newCutPhone(t)
	ph.install(ph.pkg("1.0"), 0)
	c, _ := ph.start(false)
	c.broker.usage[cutID] = map[string]*permUse{ui.PermCamera: {Last: c.now().UnixMilli(), Count: 1}}
	c.broker.saveUsage()
	if !c.broker.usageW.flush(raceScale * time.Minute) {
		t.Fatal("the use still being written")
	}
	var forgotten atomic.Bool
	saved := writeUsage
	writeUsage = func(path string, raw []byte, perm fs.FileMode) error {
		time.Sleep(200 * time.Millisecond)
		err := saved(path, raw, perm)
		if !strings.Contains(string(raw), cutID) {
			forgotten.Store(true)
		}
		return err
	}
	t.Cleanup(func() { writeUsage = saved })
	savedStep := removeStep
	t.Cleanup(func() { removeStep = savedStep })
	var steps []string
	removeStep = func(step string) {
		if step == "forgotten" && !forgotten.Load() {
			t.Error("the records forgotten before the uses were on the disk")
		}
		steps = append(steps, step)
	}
	c.removeHere(c.appByID(cutID))
	if !slices.Contains(steps, "forgotten") || c.appByID(cutID) != nil {
		t.Fatalf("not uninstalled: %v", steps)
	}
	var onDisk map[string]map[string]*permUse
	if _, err := statefile.ReadJSON(c.broker.usagePath(), &onDisk); err != nil || onDisk[cutID] != nil {
		t.Fatalf("on the disk after the uninstall: %v, %v", onDisk, err)
	}
}
