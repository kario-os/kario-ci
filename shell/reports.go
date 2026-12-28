package shell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// Problem reports (docs/40-testing.md §13): when an app, the Shell or its
// renderer crashes or stops answering, the kernel's panic or lockup
// ended the boot before, or the kernel warns of a task or its workqueues
// stuck (kernelwarn.go), the Shell keeps a short report a user or a
// tester can pass on: what, when, the system's version and a few lines of
// log. The lines are the system's own log with numbers,
// addresses, links and quoted text taken out; of an app's own log (an app
// may print what the user wrote) only the lines that say where in its code
// it was (stack frames) go in. Each report is a file of its own in the
// state directory's reports/, so a Shell whose loop is stuck, and the next
// Shell after one that crashed, write one without the loop. A quiet
// notification in Settings' name offers to save new reports to Files
// (which a computer the user trusts gets over USB) or share them; Settings
// › Developer options lists them; the test kit's collect takes them.
// Nothing is sent anywhere by the system.

const (
	reportsDir = "reports"
	// shellCrashFile (in reportsDir): the Go runtime writes the Shell's
	// last words there as well (debug.SetCrashOutput).
	shellCrashFile = "shell-crash.txt"
	notifiedFile   = "notified"
	// lastBootFile: the boot whose phone-lastboot record has had its
	// report, so a restarted Shell does not report it again.
	lastBootFile    = "lastboot"
	maxReports      = 30
	reportLines     = 20
	reportLineRunes = 200
	// The same problem again within reportMerge counts on its report.
	reportMerge = time.Hour
)

const (
	reportCrash = "crash"
	reportHang  = "hang"

	reportApp      = "app"
	reportShell    = "shell"
	reportRenderer = "renderer"
	reportKernel   = "kernel"
)

// A Report is one problem, as kept and as the kit collects it.
type Report struct {
	// ID is the report's time in Unix milliseconds (one later where two
	// fall in the same millisecond); its file is <ID>.json.
	ID   int64     `json:"id"`
	Time time.Time `json:"time"`
	// Last and Count: the latest time it happened again, and how often it
	// happened in all.
	Last  time.Time `json:"last,omitempty"`
	Count int       `json:"count"`
	// Kind is reportCrash or reportHang; Who what it happened to
	// (reportApp, reportShell, reportRenderer, reportKernel), Name which
	// one (the app's ID, the renderer's program), Label its name as shown.
	Kind       string   `json:"kind"`
	Who        string   `json:"who"`
	Name       string   `json:"name"`
	Label      string   `json:"label,omitempty"`
	AppVersion string   `json:"app_version,omitempty"`
	System     string   `json:"system"`
	SKU        string   `json:"sku,omitempty"`
	Kernel     string   `json:"kernel,omitempty"`
	Reason     string   `json:"reason"`
	Log        []string `json:"log,omitempty"`
}

func (r *Report) last() time.Time {
	if r.Last.IsZero() {
		return r.Time
	}
	return r.Last
}

type reportStore struct {
	loaded bool
	// locked: the reports' directory is (statefile.ErrLocked), so they
	// are kept in memory only, as without a state directory.
	locked bool
	list   []Report
	// notified: the newest report a notification has covered (kept, so
	// the Shell after a crash tells of the report the crash left);
	// covered: the reports the notification up now tells of.
	notified int64
	covered  []int64
	// files: the file in Files a report was saved to.
	files map[int64]string
	w     reportWriter
	// kernel: the kernel's warnings read this boot (kernelwarn.go).
	kernel kernelWarns
}

func (c *Core) reportDir() string { return filepath.Join(c.cfg.StateDir, reportsDir) }

func reportPath(dir string, id int64) string {
	return filepath.Join(dir, strconv.FormatInt(id, 10)+".json")
}

// writeReport writes one report's file; any goroutine.
func writeReport(dir string, r Report) error {
	raw, _ := json.MarshalIndent(r, "", "  ")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return statefile.Write(reportPath(dir, r.ID), append(raw, '\n'), 0o600)
}

// readReports is the reports in dir, oldest first.
func readReports(dir string) []Report {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var out []Report
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		var r Report
		if err != nil || json.Unmarshal(raw, &r) != nil || reportPath(dir, r.ID) != p {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// reportWriter writes and removes the reports' files off the loop, in
// order: the fsyncs wait for the disk.
type reportWriter struct {
	mu      sync.Mutex
	jobs    []func()
	writing bool
}

// onDisk has f run off the loop on the reports' directory; a Shell without
// a state directory, or with that directory locked, keeps its reports in
// memory.
func (c *Core) onDisk(f func(dir string)) {
	if c.cfg.StateDir == "" || c.reports.locked {
		return
	}
	dir := c.reportDir()
	c.reports.w.do(func() { f(dir) })
}

func (w *reportWriter) do(f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobs = append(w.jobs, f)
	if !w.writing {
		w.writing = true
		go w.run()
	}
}

func (w *reportWriter) run() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for len(w.jobs) > 0 {
		f := w.jobs[0]
		w.jobs = w.jobs[1:]
		w.mu.Unlock()
		f()
		w.mu.Lock()
	}
	w.writing = false
}

// flush waits up to d for the files to be written; whether they were.
func (w *reportWriter) flush(d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(2 * time.Millisecond) {
		w.mu.Lock()
		busy := w.writing
		w.mu.Unlock()
		if !busy {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
	}
}

func (c *Core) loadReports() {
	s := &c.reports
	if s.loaded {
		return
	}
	s.loaded = true
	s.files = map[int64]string{}
	if c.cfg.StateDir == "" {
		return
	}
	if s.locked = statefile.DirCrypt(c.reportDir()) == statefile.Locked; s.locked {
		c.log.Printf("report: %s is locked; reports kept in memory only", c.reportDir())
		return
	}
	s.list = readReports(c.reportDir())
	raw, _ := os.ReadFile(filepath.Join(c.reportDir(), notifiedFile))
	s.notified, _ = strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}

// Reports are the kept reports, oldest first.
func (c *Core) Reports() []Report {
	c.loadReports()
	return c.reports.list
}

// report keeps r (the same problem within reportMerge counts on the
// report it had) and tells the user; on the loop.
func (c *Core) report(r Report) {
	c.loadReports()
	s := &c.reports
	if r.Time.IsZero() {
		r.Time = c.now()
	}
	r.System, r.SKU, r.Kernel = SystemVersion, c.cfg.SKU.ID, kernelRelease()
	r.Reason, _ = cutRunes(r.Reason, reportLineRunes)
	r.Log = r.Log[:min(len(r.Log), reportLines)]
	if c.mergeReport(r) {
		return
	}
	r.ID, r.Count = r.Time.UnixMilli(), 1
	if n := len(s.list); n > 0 && s.list[n-1].ID >= r.ID {
		r.ID = s.list[n-1].ID + 1
	}
	s.list = append(s.list, r)
	var gone []int64
	for len(s.list) > maxReports {
		gone = append(gone, s.list[0].ID)
		s.list = s.list[1:]
	}
	c.onDisk(func(dir string) {
		c.reportWritten(writeReport(dir, r))
		for _, id := range gone {
			_ = os.Remove(reportPath(dir, id))
		}
	})
	c.log.Printf("report %d: %s of %s %s: %s", r.ID, r.Kind, r.Who, r.Name, r.Reason)
	c.reportsNotify(r.ID)
}

// mergeReport counts r on the report of the same problem within
// reportMerge, if there is one.
func (c *Core) mergeReport(r Report) bool {
	s := &c.reports
	for i := len(s.list) - 1; i >= 0; i-- {
		p := &s.list[i]
		if p.ID == r.ID || p.Kind != r.Kind || p.Who != r.Who || p.Name != r.Name || p.Reason != r.Reason || r.Time.Sub(p.last()) >= reportMerge {
			continue
		}
		p.Count, p.Last = max(p.Count, 1)+1, r.Time
		if len(r.Log) > 0 {
			p.Log = r.Log
		}
		again := *p
		c.onDisk(func(dir string) {
			c.reportWritten(writeReport(dir, again))
			if r.ID != 0 {
				_ = os.Remove(reportPath(dir, r.ID))
			}
		})
		c.log.Printf("report %d: %s of %s %s again (%d times)", p.ID, p.Kind, p.Who, p.Name, p.Count)
		c.reportsNotify(p.ID)
		return true
	}
	return false
}

func (c *Core) reportWritten(err error) {
	if err != nil {
		c.log.Printf("report: %v", err)
	}
}

// adoptReport lists a report written off the loop (the loop's watchdog)
// and tells the user; on the loop.
func (c *Core) adoptReport(r Report) {
	c.loadReports()
	s := &c.reports
	for _, x := range s.list {
		if x.ID == r.ID {
			c.reportsNotify(r.ID)
			return
		}
	}
	if c.mergeReport(r) {
		return
	}
	s.list = append(s.list, r)
	sort.Slice(s.list, func(i, j int) bool { return s.list[i].ID < s.list[j].ID })
	c.reportsNotify(r.ID)
}

// reportByID is the kept report id, or nil.
func (c *Core) reportByID(id int64) *Report {
	c.loadReports()
	for i := range c.reports.list {
		if c.reports.list[i].ID == id {
			return &c.reports.list[i]
		}
	}
	return nil
}

// reportTitle says what happened, as the user reads it.
func (c *Core) reportTitle(r *Report) string {
	name := firstNonEmpty(r.Label, r.Name)
	if a := c.appByID(r.Name); r.Who == reportApp && a != nil {
		name = a.M.Name
	}
	switch {
	case r.Who == reportShell && r.Kind == reportHang:
		return tr.T("The system stopped responding")
	case r.Who == reportShell:
		return tr.T("The system restarted after a crash")
	case r.Who == reportKernel && r.Name != kernelWhole:
		return tr.T("Part of the system got stuck")
	case r.Who == reportKernel && r.Kind == reportHang:
		return tr.T("The phone froze and restarted")
	case r.Who == reportKernel:
		return tr.T("The phone restarted after a kernel crash")
	case r.Who == reportRenderer:
		return tr.T("The screen's renderer crashed")
	case r.Kind == reportHang:
		return tr.T("“%s” stopped responding", name)
	}
	return tr.T("“%s” crashed", name)
}

// NotifiedReports: the reports the notification up now tells of
// (selftest), newest first; nil without one.
func (c *Core) NotifiedReports() []int64 {
	if c.reportsNotif() == nil {
		return nil
	}
	return c.reports.covered
}

func (c *Core) reportsNotif() *notif {
	for _, n := range c.notifs {
		if n.app != nil && n.app.M.ID == appSettings && n.n.ID == ui.NotifReports {
			return n
		}
	}
	return nil
}

// reportsNotify puts up the notification of new reports with id added,
// in Settings' name and quietly: no banner, no sound, the screen left off
// (whatever stopped has stopped; nothing waits for the user).
func (c *Core) reportsNotify(id int64) {
	s := &c.reports
	set := c.appByID(appSettings)
	if set == nil {
		return
	}
	old := c.reportsNotif()
	if old == nil {
		s.covered = nil
	}
	covered := []int64{id}
	for _, x := range s.covered {
		if x != id && c.reportByID(x) != nil {
			covered = append(covered, x)
		}
	}
	s.covered = covered
	if id > s.notified {
		s.notified = id
		mark := []byte(strconv.FormatInt(id, 10) + "\n")
		c.onDisk(func(dir string) {
			if err := os.MkdirAll(dir, 0o700); err == nil {
				c.reportWritten(statefile.Write(filepath.Join(dir, notifiedFile), mark, 0o600))
			}
		})
	}
	var titles []string
	for _, x := range covered {
		titles = append(titles, c.reportTitle(c.reportByID(x)))
	}
	n := ui.Notification{ID: ui.NotifReports, Title: titles[0],
		Body:    tr.T("A problem report is kept on the phone, nothing is sent. Save it to Files (a computer you trust gets it over USB) or share it."),
		Actions: []ui.Action{{ID: "save", Label: tr.T("Save to Files"), Key: "u"}, {ID: "share", Label: tr.T("Share"), Key: "s"}}}
	if len(titles) > 1 {
		n.Title = tr.T("%d problem reports", len(titles))
		n.Body = strings.Join(titles[:min(3, len(titles))], tr.T(", ")) + "\n" +
			tr.T("Kept on the phone, nothing is sent. Save them to Files (a computer you trust gets them over USB) or share them.")
	}
	if old != nil {
		old.n, old.at, old.seen = n, time.Now(), false
	} else {
		c.notifs = append([]*notif{{app: set, n: n, at: time.Now()}}, c.notifs...)
		c.trimNotifs(set)
	}
	if c.sys != nil {
		if top := c.sys.top(); top != nil && top.S.ID == "sys.notifs" {
			top.replace(c.systemScreen("sys.notifs"))
		}
	}
}

// reportsAtStart tells of the reports no notification has covered: what
// the previous Shell left as it crashed or hung.
func (c *Core) reportsAtStart() {
	c.loadReports()
	for _, r := range c.reports.list {
		if r.ID > c.reports.notified {
			c.reportsNotify(r.ID)
		}
	}
}

// reportNotifAction runs the notification's save and share for the
// reports it covers.
func (c *Core) reportNotifAction(n *notif, action string) bool {
	if n.app == nil || n.app.M.ID != appSettings || n.n.ID != ui.NotifReports {
		return false
	}
	ids := c.reports.covered
	c.reports.covered = nil
	switch action {
	case "save":
		c.saveReports(ids, nil)
	case "share":
		c.saveReports(ids, func(f *fileItem) { c.shareReportFile(n.app, f) })
	}
	return true
}

// reportAction is Settings' save, share or delete of one report.
func (c *Core) reportAction(key string, v float64) error {
	id := int64(v)
	if c.reportByID(id) == nil {
		return errors.New(tr.T("This report is gone"))
	}
	switch key {
	case ui.SettingReportSave:
		c.saveReports([]int64{id}, nil)
	case ui.SettingReportShare:
		set := c.appByID(appSettings)
		if set == nil {
			return errors.New("no Settings")
		}
		c.saveReports([]int64{id}, func(f *fileItem) { c.shareReportFile(set, f) })
	case ui.SettingReportDelete:
		s := &c.reports
		for i := range s.list {
			if s.list[i].ID == id {
				s.list = append(s.list[:i], s.list[i+1:]...)
				break
			}
		}
		c.onDisk(func(dir string) { _ = os.Remove(reportPath(dir, id)) })
		if n := c.reportsNotif(); n != nil {
			var left []int64
			for _, x := range s.covered {
				if x != id {
					left = append(left, x)
				}
			}
			if s.covered = left; len(left) == 0 {
				c.dropNotif(n)
			} else {
				c.reportsNotify(left[0])
			}
		}
	}
	return nil
}

func (c *Core) dropNotif(n *notif) {
	for i, x := range c.notifs {
		if x == n {
			c.notifs = append(c.notifs[:i], c.notifs[i+1:]...)
			break
		}
	}
	if c.sys != nil {
		if top := c.sys.top(); top != nil && top.S.ID == "sys.notifs" {
			top.replace(c.systemScreen("sys.notifs"))
		}
	}
}

// saveReports puts the reports, as one text file, into Files (once: a
// report saved before and still there is not saved again), then runs then.
func (c *Core) saveReports(ids []int64, then func(*fileItem)) {
	var reps []*Report
	for _, id := range ids {
		if r := c.reportByID(id); r != nil {
			reps = append(reps, r)
		}
	}
	if len(reps) == 0 || c.files == nil {
		c.showToast(tr.T("This report is gone"))
		return
	}
	key := reps[0].ID
	if len(reps) == 1 {
		if f := c.files.get(c.reports.files[key]); f != nil {
			c.reportSaved(f, then)
			return
		}
	}
	name, raw := reportText(reps)
	f, err := c.files.add(c.files.freeName(name), raw, c.now())
	if err != nil {
		c.showToast(tr.T("Not saved: %v", err))
		return
	}
	if len(reps) == 1 {
		c.reports.files[key] = f.ID
	}
	c.log.Printf("report: %d saved to file %s", len(reps), f.ID)
	c.reportSaved(f, then)
}

func (c *Core) reportSaved(f *fileItem, then func(*fileItem)) {
	if then != nil {
		then(f)
		return
	}
	c.showToast(tr.T("Saved to Files as “%s”: a computer you trust gets it over USB", f.Name))
}

// shareReportFile opens the share sheet for the saved report, from app.
func (c *Core) shareReportFile(from *App, f *fileItem) {
	c.files.grant(permKey(from, ""), f)
	c.share(from, "", ui.ShareArgs{Kind: "file", File: f.ID}, func(_ any, err error) {
		if err != nil && !ui.Cancelled(err) {
			c.showToast(tr.T("Saved to Files as “%s”; not shared: %v", f.Name, err))
		}
	})
}

// reportText is the reports as a text file a person reads; in English,
// as it goes to the system's developers.
func reportText(reps []*Report) (string, []byte) {
	var b bytes.Buffer
	for i, r := range reps {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "Kario problem report %d\n", r.ID)
		fmt.Fprintf(&b, "What:    %s of %s %s", r.Kind, r.Who, r.Name)
		if r.AppVersion != "" {
			fmt.Fprintf(&b, " %s", r.AppVersion)
		}
		fmt.Fprintf(&b, "\nWhen:    %s", r.Time.Format(time.RFC3339))
		if r.Count > 1 {
			fmt.Fprintf(&b, " (%d times, the last %s)", r.Count, r.last().Format(time.RFC3339))
		}
		fmt.Fprintf(&b, "\nSystem:  %s, SKU %s, kernel %s\n", r.System, firstNonEmpty(r.SKU, "-"), firstNonEmpty(r.Kernel, "-"))
		fmt.Fprintf(&b, "Reason:  %s\n", r.Reason)
		if len(r.Log) > 0 {
			b.WriteString("Log (the system's own; numbers, addresses, links and quoted text left out):\n")
			for _, l := range r.Log {
				b.WriteString("  " + l + "\n")
			}
		}
	}
	b.WriteString("\nNothing else from the phone is in this file. Read it before you send it on.\n")
	r := reps[0]
	name := fmt.Sprintf("kario-report-%s-%s-%s.txt", r.Time.Format("20060102-150405"), r.Who, r.Kind)
	if len(reps) > 1 {
		name = fmt.Sprintf("kario-reports-%s.txt", r.Time.Format("20060102-150405"))
	}
	return name, b.Bytes()
}

// reportsView is Settings' list, newest first.
func (c *Core) reportsView() []map[string]any {
	list := c.Reports()
	out := []map[string]any{}
	for i := len(list) - 1; i >= 0; i-- {
		r := &list[i]
		out = append(out, map[string]any{"id": r.ID, "title": c.reportTitle(r), "time": r.Time, "last": r.last(),
			"count": r.Count, "kind": r.Kind, "who": r.Who, "name": r.Name, "app_version": r.AppVersion,
			"system": r.System, "reason": r.Reason, "log": r.Log})
	}
	return out
}

// The log's filters. scrub takes out of a line of the system's log what
// could be the user's: e-mail addresses, links, IP and MAC addresses,
// quoted text (names the user gave, network names), and numbers of seven
// digits or more (phone numbers, IMEIs, card numbers); dates and hex
// addresses (0x...) stay. codeLines keeps of a process's log only the
// lines shaped like a stack trace, scrubbed, a Go frame's arguments left
// out.
var (
	scrubEmail  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	scrubLink   = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"<>]+`)
	scrubQuoted = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|“[^”]*”`)
	scrubAddr   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b|(?:[0-9A-Fa-f]{1,4})?(?::[0-9A-Fa-f]{0,4}){4,7}`)
	scrubNumber = regexp.MustCompile(`0[xX][0-9A-Fa-f]+|\d{4}-\d{2}-\d{2}|\+?\d(?:[ -]?\d){6,}`)
	traceShape  = regexp.MustCompile(`^(?:panic: |fatal error: |SIG[A-Z]+: |\[signal |goroutine \d+ \[|created by |\s+at |\t\S+:\d+|panic\(|[\w.\-/]+\.(?:\(\*?\w+\)\.)?\w[\w.\-]*(?:\[\.\.\.\])?\()`)
	crashHead   = regexp.MustCompile(`^(?:panic: |fatal error: |SIG[A-Z]+: )`)
)

func scrub(line string) string {
	line = scrubEmail.ReplaceAllString(line, "<email>")
	line = scrubLink.ReplaceAllString(line, "<link>")
	line = scrubQuoted.ReplaceAllString(line, `"…"`)
	line = scrubAddr.ReplaceAllString(line, "<address>")
	line = scrubNumber.ReplaceAllStringFunc(line, func(m string) string {
		if strings.HasPrefix(strings.ToLower(m), "0x") || (len(m) == 10 && m[4] == '-' && m[7] == '-') {
			return m
		}
		return "<number>"
	})
	if kept, more := cutRunes(line, reportLineRunes); more {
		line = kept + "…"
	}
	return line
}

// scrubbed is the last n lines of the system's log, scrubbed.
func scrubbed(lines []string, n int) []string {
	var out []string
	for _, l := range lines[max(0, len(lines)-n):] {
		if strings.TrimSpace(l) != "" {
			out = append(out, scrub(l))
		}
	}
	return out
}

func codeLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if !traceShape.MatchString(l) {
			continue
		}
		if l[0] != '\t' && l[0] != ' ' && !strings.Contains(l, ": ") && strings.HasSuffix(l, ")") {
			if i := strings.LastIndex(l, "("); i > 0 {
				l = l[:i] + "(…)"
			}
		}
		out = append(out, scrub(strings.TrimRight(l, " ")))
	}
	return out
}

// logTail is the last n lines of a log file, read from its last 16 KB
// (on the loop: the logs are in /run).
func logTail(path string, n int) []string {
	const tail = 16 << 10
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > tail {
		_, _ = f.Seek(st.Size()-tail, io.SeekStart)
	}
	raw, _ := io.ReadAll(io.LimitReader(f, tail))
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	return lines[max(0, len(lines)-n):]
}

// KeepCrashOutput has the Go runtime write the Shell's last words (an
// unhandled panic, a fatal error, the abort of systemd's watchdog) into
// the reports' directory as well as to stderr; what the previous Shell
// left there becomes a report, and so does a kernel panic or lockup that
// ended the boot before. Once, before the loop runs. Where the reports'
// directory is locked, neither: the last words go to stderr only, and
// whether the boot before had its report is not there to read.
func (c *Core) KeepCrashOutput() {
	if c.loadReports(); c.reports.locked {
		return
	}
	dir := c.reportDir()
	path := filepath.Join(dir, shellCrashFile)
	prev, _ := os.ReadFile(path)
	st, _ := os.Stat(path)
	err := os.MkdirAll(dir, 0o700)
	if err == nil {
		var f *os.File
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			err = debug.SetCrashOutput(f, debug.CrashOptions{})
			f.Close()
		}
	}
	if err != nil {
		c.log.Printf("report: the Shell's crash output: %v", err)
	}
	if len(bytes.TrimSpace(prev)) > 0 {
		lines := strings.Split(strings.TrimRight(string(prev), "\n"), "\n")
		reason := "crashed"
		for _, l := range lines {
			if crashHead.MatchString(l) {
				reason = scrub(l)
				break
			}
		}
		r := Report{Kind: reportCrash, Who: reportShell, Name: "phone-shell", Reason: reason, Log: codeLines(lines)}
		if st != nil {
			r.Time = st.ModTime().In(c.zone())
		}
		c.report(r)
	}
	c.reportLastBoot()
	c.reportsAtStart()
}

// reportLastBoot reports how the boot before ended where the kernel says
// why (phone-lastboot's record, hal/lastboot): a panic, or a lockup
// detector's panic or warning; once a boot. A reset that kept the RAM
// without a detector's line is not reported: it may be the user's long
// press.
func (c *Core) reportLastBoot() {
	if c.cfg.StateDir == "" {
		return
	}
	if lastboot.Locked(c.cfg.StateDir) {
		c.log.Printf("report: %s is locked; how the boot before ended is not reported", filepath.Join(c.cfg.StateDir, lastboot.Dir))
		return
	}
	rec, ok := lastboot.Read(c.cfg.StateDir)
	if !ok {
		return
	}
	last := rec.Last
	var kind string
	switch {
	case last.Reason == lastboot.Panic:
		kind = reportCrash
	case last.Reason == lastboot.Watchdog && last.Summary != "":
		kind = reportHang
	default:
		return
	}
	if raw, _ := os.ReadFile(filepath.Join(c.reportDir(), lastBootFile)); strings.TrimSpace(string(raw)) == rec.Boot {
		return
	}
	var lines []string
	for _, f := range last.Trace {
		lines = append(lines, scrub(f))
	}
	c.report(Report{Time: last.Found.In(c.zone()), Kind: kind, Who: reportKernel, Name: kernelWhole,
		Reason: scrub(firstNonEmpty(last.Summary, "Kernel panic")), Log: lines})
	mark := []byte(rec.Boot + "\n")
	c.onDisk(func(dir string) {
		if err := os.MkdirAll(dir, 0o700); err == nil {
			c.reportWritten(statefile.Write(filepath.Join(dir, lastBootFile), mark, 0o600))
		}
	})
}

// runLog is the last n lines of a log in the run directory, scrubbed.
func (c *Core) runLog(name string, n int) []string {
	if c.cfg.RunDir == "" {
		return nil
	}
	return scrubbed(logTail(filepath.Join(c.cfg.RunDir, name), n), n)
}

// rendererCrashed reports the renderer at path ending by itself; on the
// loop.
func (c *Core) rendererCrashed(path, reason string) {
	c.report(Report{Kind: reportCrash, Who: reportRenderer, Name: filepath.Base(path), Reason: reason,
		Log: c.runLog("gui.log", reportLines)})
}

// loopHangReport is the report of a loop that has not turned since
// stuckFor ago, written by the loop's watchdog (off the loop); the loop
// lists it once it turns again, the next Shell if it never does.
func (c *Core) loopHangReport(stuckFor time.Duration, where string) (Report, error) {
	now := time.Now()
	r := Report{ID: now.UnixMilli(), Time: now, Count: 1, Kind: reportHang, Who: reportShell, Name: "phone-shell",
		System: SystemVersion, SKU: c.cfg.SKU.ID, Kernel: kernelRelease(),
		Reason: fmt.Sprintf("the loop has not turned for %s", loopStuck)}
	r.Log = append([]string{""}, c.runLog("shell.log", reportLines-1)...)
	return r, c.loopHangWhere(&r, stuckFor, where)
}

// loopHangWhere has a loop hang report say where the loop stands after
// stuckFor and writes it (again: while the memory thrashes the watchdog
// finds the place only after the report is made).
func (c *Core) loopHangWhere(r *Report, stuckFor time.Duration, where string) error {
	r.Log[0] = scrub("for " + stuckFor.Round(time.Second).String() + ": " + where)
	if c.cfg.StateDir == "" {
		return nil
	}
	return writeReport(c.reportDir(), *r)
}
