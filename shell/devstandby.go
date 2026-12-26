package shell

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/hal/powerlog"
	"github.com/kario-os/kario/ui"
)

// phone-dev standby-report (28-battery.md §5.1): where a standby night's
// battery went, from the power log's last hours and the kernel's counters
// now (hal/powerlog's Standby), measured against the SKU's battery where
// it names one (hal/powerlog's Budget), with what the Shell knows now
// (its wake audit, pushd's heartbeat, why the phone is awake, the apps'
// own connections). The text is the answer; the Shell keeps it as a zip in
// the developer directory with the logs, phone-powerlog report's tables
// of the same hours and the kernel's files, for the report pack. It reads
// counters about the phone, nothing of the user's, so its gate is the bug
// report's (devConsoleGate): root on a bring-up image needs no developer
// mode.

const devStandbyReadme = `Kario standby report (phone-dev standby-report)

  standby.txt     the report: the last hours of the power log hour by hour
                  (battery, time suspended, wakes by what ended them, the
                  modem's and Wi-Fi's interrupts, the Shell's timers, push
                  heartbeats, each app's network wakes, the screen on),
                  the kernel's counters since boot, the night against
                  the battery's budget where the SKU names one, and the
                  Shell now
  report.txt      phone-powerlog report of the same hours: every table of
                  the power log (CPU time, frequencies, idle states, ...)
  power.jsonl     the power log (power.jsonl.1: the one before it)
  shell.json      the Shell now: its wake audit, pushd's heartbeat, why the
                  phone is awake, the apps' own connections over a day
  raw/            the kernel's files now: /proc/interrupts, the wake-up
                  sources (sysfs and debugfs), /sys/power and suspend_stats,
                  the power supplies, the CPU idle states (s2idle), qcom_stats,
                  the power domains; what may hold the SoC up suspended: the
                  regulators (sysfs, regulator_summary), the interconnect's
                  votes, the crystal's and the audio block's clocks, each
                  device's runtime PM and state_synced, devices_deferred,
                  the remote processors, the interrupts' wake settings,
                  the sound cards' streams and ASoC's bias levels, the
                  radios' rfkill switches, cmd-db, the kernel's command
                  line and, last, clk_summary (reading it resumes the
                  clock controllers)

The counters name apps, services and hardware; nothing of the user's is in
it (28-battery.md §5.1).
`

// standbyShell is the Shell's part of the standby report, as it is now.
type standbyShell struct {
	Sleeps     bool                        `json:"sleeps"`
	Awake      string                      `json:"awake_because,omitempty"`
	Wakes      WakeCounts                  `json:"screen_off_wakes"`
	Timers     int64                       `json:"screen_off_timers_since_start"`
	Events     int64                       `json:"screen_off_events_since_start"`
	Sources    map[string]int64            `json:"screen_off_events_by_source_since_start,omitempty"`
	PushUp     bool                        `json:"push_connected"`
	PushEvery  float64                     `json:"push_heartbeat_s,omitempty"`
	LastPush   time.Time                   `json:"last_push,omitzero"`
	Beats      int64                       `json:"push_beats_since_start"`
	Pushes     int64                       `json:"pushes_since_start"`
	NetWakes   map[string]int64            `json:"net_wakes_since_start,omitempty"`
	Keepalive  map[string]*ui.KeepaliveUse `json:"own_connections_last_day,omitempty"`
	stateDir   string
	keepWindow time.Duration
	sku        string
	battery    *powerlog.Battery
}

// standbyState is the report's part of the Shell's state; on the loop.
func (c *Core) standbyState() standbyShell {
	now := time.Now()
	st := standbyShell{Sleeps: c.sleep.sys != nil && c.sleep.allowed, Awake: c.sleep.why, Wakes: c.wakes.counts(now),
		PushUp: c.pushUp, PushEvery: c.keep.pushEvery.Seconds(), LastPush: c.keep.lastPush,
		Beats: c.sleep.counts.beats, Pushes: c.sleep.counts.pushes, NetWakes: maps.Clone(c.sleep.counts.net),
		stateDir: c.cfg.StateDir, keepWindow: keepaliveUseKept, sku: c.cfg.SKU.ID, battery: c.cfg.SKU.Battery}
	st.Timers, st.Events = c.wakes.totals()
	st.Sources = c.wakes.bySource(wakeSourcesShown)
	for _, id := range c.keepaliveApps() {
		if u := c.KeepaliveUse(id); u != nil {
			if st.Keepalive == nil {
				st.Keepalive = map[string]*ui.KeepaliveUse{}
			}
			st.Keepalive[id] = u
		}
	}
	return st
}

// lines is the Shell's part of the report's text.
func (st standbyShell) lines(now time.Time) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("The Shell now")
	switch {
	case !st.Sleeps:
		p("  sleep: this phone does not suspend (the board's SKU says it cannot be woken, or no key can wake it)")
	case st.Awake != "":
		p("  sleep: suspends with the screen off; awake now: %s", st.Awake)
	default:
		p("  sleep: suspends with the screen off")
	}
	switch {
	case !st.PushUp:
		p("  push: no connection to phone-pushd")
	case st.PushEvery > 0 && !st.LastPush.IsZero():
		p("  push: a heartbeat every %s, the last %s ago", standbySpan(time.Duration(st.PushEvery*float64(time.Second))), standbySpan(now.Sub(st.LastPush)))
	default:
		p("  push: no heartbeat heard yet")
	}
	if st.Wakes.Dark {
		p("  wake audit: the screen off for %.0f s: %d timer wakes, %d loop events, %d housekeeping turns, %d frame timers",
			st.Wakes.Seconds, st.Wakes.Instants, st.Wakes.Events, st.Wakes.Turns, st.Wakes.Frames)
	} else {
		p("  wake audit: the screen is on (it counts while the screen is off)")
	}
	if len(st.Sources) > 0 {
		var top []string
		for _, k := range slices.SortedFunc(maps.Keys(st.Sources), func(a, b string) int {
			return cmp.Or(cmp.Compare(st.Sources[b], st.Sources[a]), cmp.Compare(a, b))
		}) {
			top = append(top, fmt.Sprintf("%s %d", k, st.Sources[k]))
		}
		p("  loop events with the screen off since the Shell started (%d), by what they ran: %s", st.Events, strings.Join(top, ", "))
	}
	for _, id := range slices.Sorted(maps.Keys(st.Keepalive)) {
		u := st.Keepalive[id]
		p("  own connection of %s over the last %s: %d wakes of its own, %d heartbeats on other wakes, %d data wakes, about %.1f mAh", id, standbySpan(st.keepWindow), u.Own, u.Shared, u.Data, u.MAh)
	}
	return b.String()
}

// standbySpan is d as the report says it.
func standbySpan(d time.Duration) string { return d.Round(time.Second).String() }

// build is the report's text of the hours to now, and its zip; off the
// loop.
func (st standbyShell) build(now time.Time, hours int) (string, []byte, error) {
	from := now.Add(-time.Duration(hours) * time.Hour)
	var logs []string
	var recs []powerlog.Record
	if st.stateDir != "" {
		logs = powerlog.Files(st.stateDir)
		recs, _, _ = powerlog.ReadFiles(logs...)
	}
	cur := powerlog.Now()
	var text bytes.Buffer
	if err := powerlog.Standby(&text, recs, from, now, &cur); err != nil {
		return "", nil, err
	}
	if st.battery != nil {
		text.WriteString("\n")
		if err := powerlog.Budget(&text, recs, from, now, st.sku, *st.battery); err != nil {
			return "", nil, err
		}
	}
	text.WriteString("\n" + st.lines(now))

	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	add := func(name string, body []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	}
	var tables bytes.Buffer
	_ = powerlog.Report(&tables, recs, from, now)
	shell, _ := json.MarshalIndent(st, "", "  ")
	files := []powerlog.RawFile{
		{Name: "README.txt", Body: []byte(devStandbyReadme)},
		{Name: "standby.txt", Body: text.Bytes()},
		{Name: "report.txt", Body: tables.Bytes()},
		{Name: "shell.json", Body: append(shell, '\n')},
	}
	for _, l := range logs {
		if raw, err := os.ReadFile(l); err == nil {
			files = append(files, powerlog.RawFile{Name: filepath.Base(l), Body: raw})
		}
	}
	for _, f := range powerlog.RawFiles() {
		files = append(files, powerlog.RawFile{Name: "raw/" + f.Name, Body: f.Body})
	}
	for _, f := range files {
		if err := add(f.Name, f.Body); err != nil {
			return "", nil, err
		}
	}
	if err := z.Close(); err != nil {
		return "", nil, err
	}
	return text.String(), buf.Bytes(), nil
}

// devStandbyReport answers the report's text and keeps its zip; a zip
// that cannot be kept (no room) leaves the text, the note saying why.
func (c *Core) devStandbyReport(conn net.Conn, req devctl.Request, uid uint32) {
	var st standbyShell
	var who string
	err := c.onLoop(func() error {
		var e error
		if who, e = c.devConsoleGate(req.Via, uid); e != nil {
			return e
		}
		st = c.standbyState()
		return nil
	})
	hours := req.Hours
	if hours == 0 {
		hours = devctl.StandbyHours
	}
	var text string
	var pack []byte
	if err == nil {
		text, pack, err = st.build(time.Now(), hours)
	}
	if err != nil {
		_ = devctl.WriteReply(conn, devctl.Reply{Error: err.Error()})
		return
	}
	note, serr := c.devSave("standby", ".zip", pack)
	if serr != nil {
		note = "the zip was not kept: " + serr.Error()
	}
	c.Post(func() { c.log.Printf("dev link: standby report of %d hours for %s: %s", hours, who, note) })
	if devctl.WriteReply(conn, devctl.Reply{OK: true, Size: int64(len(text)), Note: note}) == nil {
		_, _ = conn.Write([]byte(text))
	}
}
