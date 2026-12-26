// Package calendar_test fuzzes the calendar's iCalendar parser
// (src/ics.ts), TypeScript, from Go's fuzzer as tools/cfuzz does the C
// parsers: esbuild bundles the parser with a small harness, one Node.js
// process per fuzzing worker reads the inputs as JSON lines and answers
// each one. A throw, a hang (5 s of the harness's CPU time, so that a
// loaded host does not make one), events past the bounds or a file that
// does not read back as itself after being written fails the input; a
// hung harness is replaced for the next input. The target is skipped
// without Node.js ($KARIO_NODE or node on PATH).
package calendar_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evanw/esbuild/pkg/api"
)

const harness = `
import { parseICS, serialiseICS } from "./src/ics.ts";
import { vzoneSpans } from "./src/vtz.ts";
import { createInterface } from "node:readline";
const strip = (events, first) => events.map((e, i) => ({ ...e, id: "", uid: first && !first[i]?.uid ? "" : e.uid }));
for await (const line of createInterface({ input: process.stdin })) {
  let out;
  try {
    const text = JSON.parse(line);
    let n = 0;
    const a = parseICS(text, () => "f" + ++n);
    const bad = a.events.find((e) => [...e.title].length > 200 || [...e.notes].length > 2000 || [...e.location].length > 200 || e.alarms.length > 4 || e.exdates.length > 200 || (e.attendees?.length ?? 0) > 50 || (e.attendees ?? []).some((x) => [...x.name].length > 100 || [...x.addr].length > 200));
    const zones = Object.values(a.zones);
    const badZone = zones.find((z) => z.obs.length > 32 || z.obs.some((o) => o.rdates.length > 64) || vzoneSpans(z).length > 1001 || vzoneSpans(z).some((s, i, all) => !Number.isFinite(s.start) || (i > 0 && s.start <= all[i - 1].start)));
    if (a.events.length > 2000 || bad || zones.length > 16 || badZone) out = { err: "past the bounds: " + JSON.stringify(bad ?? badZone ?? a.events.length).slice(0, 300) };
    else {
      const b = parseICS(serialiseICS(a.events, "20261117T000000Z", a.zones), () => "g" + ++n);
      const x = JSON.stringify(strip(a.events)), y = JSON.stringify(strip(b.events, a.events));
      out = b.problems.length ? { err: "the written file does not read: " + JSON.stringify(b.problems.slice(0, 3)) } : x === y ? { ok: a.events.length } : { err: "a round trip changed it:\n" + x.slice(0, 600) + "\n" + y.slice(0, 600) };
    }
  } catch (e) {
    out = { err: "threw: " + (e && e.stack || e) };
  }
  process.stdout.write(JSON.stringify(out) + "\n");
}
`

type runner struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

var (
	once   sync.Once
	node   string
	script string
	setup  error

	current sync.Mutex
	run     *runner
)

// What an input may take: hungCPU of the harness's CPU time, or hungWall
// where the system does not say (or the harness stops without using it).
const (
	hungCPU  = 5 * time.Second
	hungWall = 2 * time.Minute
)

func start(t *testing.T) *runner {
	once.Do(func() {
		node = os.Getenv("KARIO_NODE")
		if node == "" {
			node, setup = exec.LookPath("node")
			if setup != nil {
				return
			}
		}
		dir, err := filepath.Abs(".")
		if err != nil {
			setup = err
			return
		}
		res := api.Build(api.BuildOptions{
			Stdin:    &api.StdinOptions{Contents: harness, ResolveDir: dir, Sourcefile: "harness.mjs", Loader: api.LoaderJS},
			Bundle:   true,
			Format:   api.FormatESModule,
			Target:   api.ES2023,
			Platform: api.PlatformNode,
			External: []string{"node:*"},
		})
		if len(res.Errors) > 0 {
			setup = errors.New(res.Errors[0].Text)
			return
		}
		f, err := os.CreateTemp("", "ics-harness-*.mjs")
		if err != nil {
			setup = err
			return
		}
		_, _ = f.Write(res.OutputFiles[0].Contents)
		f.Close()
		script = f.Name()
	})
	if setup != nil {
		t.Skipf("no harness: %v", setup)
	}
	current.Lock()
	defer current.Unlock()
	if run == nil {
		r := &runner{cmd: exec.Command(node, script)}
		r.cmd.Stderr = os.Stderr
		r.in, _ = r.cmd.StdinPipe()
		stdout, _ := r.cmd.StdoutPipe()
		r.out = bufio.NewReaderSize(stdout, 1<<20)
		if err := r.cmd.Start(); err != nil {
			t.Skipf("no harness: %v", err)
		}
		run = r
	}
	return run
}

// cpu is the harness's CPU time so far (Linux's /proc; false elsewhere).
func (r *runner) cpu() (time.Duration, bool) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", r.cmd.Process.Pid))
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	if len(f) < 13 {
		return 0, false
	}
	user, err1 := strconv.ParseInt(f[11], 10, 64)
	sys, err2 := strconv.ParseInt(f[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	// utime and stime are in USER_HZ, 100 a second on every Linux.
	return time.Duration(user+sys) * time.Second / 100, true
}

// stop ends a hung harness; the next input starts another.
func (r *runner) stop() {
	current.Lock()
	if run == r {
		run = nil
	}
	current.Unlock()
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
}

func (r *runner) parse(t *testing.T, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	line, _ := json.Marshal(text)
	if _, err := r.in.Write(append(line, '\n')); err != nil {
		r.stop()
		t.Fatalf("the harness is gone: %v", err)
	}
	type answer struct {
		OK  *int   `json:"ok"`
		Err string `json:"err"`
	}
	got := make(chan answer, 1)
	go func() {
		var a answer
		l, err := r.out.ReadBytes('\n')
		if err != nil || json.Unmarshal(l, &a) != nil {
			a.Err = "the harness answered " + string(l)
		}
		got <- a
	}()
	began := time.Now()
	cpu0, known := r.cpu()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case a := <-got:
			if a.OK == nil {
				t.Fatalf("%s\ninput: %q", a.Err, text)
			}
			return
		case <-tick.C:
			cpu, ok := r.cpu()
			waited := time.Since(began)
			if ok && known && cpu-cpu0 < hungCPU && waited < hungWall || (!ok || !known) && waited < hungCPU {
				continue
			}
			r.stop()
			t.Fatalf("the parser hung on %q (%v of CPU time, %v)", text, (cpu - cpu0).Round(10*time.Millisecond), waited.Round(time.Second))
		}
	}
}

func FuzzICS(f *testing.F) {
	f.Add("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:a@b\r\nDTSTART;TZID=America/New_York:20261124T090000\r\nDTEND;TZID=America/New_York:20261124T100000\r\n" +
		"RRULE:FREQ=WEEKLY;BYDAY=TU;UNTIL=20261222T140000Z\r\nEXDATE;TZID=America/New_York:20261208T090000\r\nSUMMARY:Stand-up\\, A\r\nDESCRIPTION:one\\ntwo\r\n" +
		"BEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:-PT15M\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	f.Add("BEGIN:VEVENT\nDTSTART;VALUE=DATE:20261001\nDTEND;VALUE=DATE:20261008\nSUMMARY:\u56fd\u5e86\nRRULE:FREQ=YEARLY;BYMONTH=10;BYMONTHDAY=1;COUNT=99999\nEND:VEVENT\n")
	f.Add("BEGIN:VEVENT\nDTSTART:20261117T013000Z\nDURATION:P1DT2H\nRECURRENCE-ID;TZID=\"Asia/Shanghai\":20261117T090000\nBEGIN:VALARM\nACTION:AUDIO\nTRIGGER;VALUE=DATE-TIME:20261117T000000Z\nEND:VALARM\nEND:VEVENT")
	f.Add("BEGIN:VEVENT\nDTSTART:2026\nEND:VTODO\nBEGIN:VEVENT\nX-;:\n \n\tEND:VEVENT")
	f.Add("BEGIN:VCALENDAR\r\nBEGIN:VTIMEZONE\r\nTZID:Customized Time Zone\r\nBEGIN:STANDARD\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500\r\n" +
		"RRULE:FREQ=YEARLY;BYDAY=1SU;BYMONTH=11\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0500\r\nTZOFFSETTO:-0400\r\n" +
		"RRULE:FREQ=YEARLY;BYDAY=2SU;BYMONTH=3;UNTIL=20370308T070000Z\r\nRDATE:20260601T020000,20270601T020000Z\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\nBEGIN:VEVENT\r\nUID:o@x\r\n" +
		"DTSTART;TZID=\"Customized Time Zone\":20261117T090000\r\nDTEND;TZID=Customized Time Zone:20261117T100000\r\nRRULE:FREQ=DAILY;BYHOUR=9,17;BYMINUTE=0,30;COUNT=9\r\n" +
		"EXDATE:20261118T140000Z\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	f.Add("BEGIN:VTIMEZONE\nTZID:a,b\nBEGIN:DAYLIGHT\nDTSTART:19700101\nTZOFFSETFROM:+1800\nTZOFFSETTO:-1859\nRRULE:FREQ=DAILY;BYHOUR=0,12\nEND:DAYLIGHT\nEND:VTIMEZONE\n" +
		"BEGIN:VEVENT\nDTSTART;TZID=a,b:20261117T000000\nRRULE:FREQ=YEARLY;BYWEEKNO=-1,53;BYYEARDAY=-366,1;BYDAY=MO;BYSETPOS=-1\nEND:VEVENT\n")
	f.Add("BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:p@x\r\nSEQUENCE:1\r\nDTSTART:20301104T190000Z\r\nSUMMARY:party\r\n" +
		"ORGANIZER;CN=\"Wang, Fang\":mailto:fang@x\r\nATTENDEE;CN=Lei;ROLE=CHAIR;PARTSTAT=x-odd;RSVP=TRUE:mailto:lei@x\r\nSTATUS:CANCELLED\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
	f.Add("BEGIN:VCALENDAR\nMETHOD:REPLY\nBEGIN:VEVENT\nUID:p@x\nRECURRENCE-ID;TZID=Nowhere:20301111T100000\nATTENDEE;PARTSTAT=DECLINED:mailto:lei@x\nEND:VEVENT\nEND:VCALENDAR\n")
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 64<<10 {
			return
		}
		start(t).parse(t, text)
	})
}

// An invitation as Outlook writes it: its zone's rules from 1601.
const outlookInvitation = "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nPRODID:Microsoft Exchange Server 2010\r\nVERSION:2.0\r\n" +
	"BEGIN:VTIMEZONE\r\nTZID:Eastern Standard Time\r\nBEGIN:STANDARD\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0500\r\n" +
	"TZOFFSETTO:-0400\r\nRRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\nORGANIZER;CN=Fang Wang:mailto:fang@example.com\r\n" +
	"ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=Lei:mailto:lei@example.com\r\n" +
	"DESCRIPTION;LANGUAGE=en-US:Weekly review\\n\r\nUID:040000008200E00074C5B7101A82E00800000000B0A1C2D3E4F5A60100000000000000001000\r\n" +
	" 0000F1E2D3C4B5A69788\r\nSUMMARY;LANGUAGE=en-US:Review\r\nDTSTART;TZID=Eastern Standard Time:20261117T090000\r\n" +
	"DTEND;TZID=Eastern Standard Time:20261117T100000\r\nRRULE:FREQ=WEEKLY;UNTIL=20270302T140000Z;INTERVAL=1;BYDAY=TU;WKST=SU\r\n" +
	"CLASS:PUBLIC\r\nPRIORITY:5\r\nDTSTAMP:20261116T080000Z\r\nTRANSP:OPAQUE\r\nSTATUS:CONFIRMED\r\nSEQUENCE:0\r\n" +
	"LOCATION;LANGUAGE=en-US:Room 3\r\nX-MICROSOFT-CDO-APPT-SEQUENCE:0\r\nBEGIN:VALARM\r\nDESCRIPTION:REMINDER\r\n" +
	"TRIGGER;RELATED=START:-PT15M\r\nACTION:DISPLAY\r\nEND:VALARM\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

// hostile is a file of 16 zones (the most a file keeps) of n observances
// each, their DTSTART and RRULE ("DTSTART RRULE") taken in turn from
// rules, and an event on each zone, so that each zone's rules are expanded.
func hostile(n int, rules ...string) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\n")
	for z := 0; z < 16; z++ {
		fmt.Fprintf(&b, "BEGIN:VTIMEZONE\r\nTZID:z%d\r\n", z)
		for o := 0; o < n; o++ {
			dt, rule, _ := strings.Cut(rules[(z*n+o)%len(rules)], " ")
			fmt.Fprintf(&b, "BEGIN:STANDARD\r\nDTSTART:%s\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nRRULE:%s\r\nEND:STANDARD\r\n", dt, rule)
		}
		b.WriteString("END:VTIMEZONE\r\n")
	}
	for z := 0; z < 16; z++ {
		fmt.Fprintf(&b, "BEGIN:VEVENT\r\nUID:%d@x\r\nDTSTART;TZID=z%d:20261117T090000\r\nEND:VEVENT\r\n", z, z)
	}
	return b.String() + "END:VCALENDAR\r\n"
}

// A real Outlook invitation, and files anyone can send whose zones' rules
// can never match, count from long ago or make a start every minute: each
// is read, written and read again within the harness's deadline.
func TestICSZonesEnd(t *testing.T) {
	var hours, minutes []string
	for i := 0; i < 60; i++ {
		if i < 24 {
			hours = append(hours, strconv.Itoa(i))
		}
		minutes = append(minutes, strconv.Itoa(i))
	}
	for _, c := range []struct{ name, text string }{
		{"Outlook", outlookInvitation},
		{"never", hostile(32, "16010101T090000 FREQ=MINUTELY;BYSETPOS=2", "16010101T090000 FREQ=MINUTELY;INTERVAL=1440;BYHOUR=5",
			"16010101T090000 FREQ=HOURLY;BYMONTH=2;BYMONTHDAY=30", "00010101T000000 FREQ=DAILY;BYMONTH=2;BYMONTHDAY=30;COUNT=5",
			"00010101T000000 FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30;COUNT=5")},
		{"counted from 1601", hostile(32, "16010101T020000 FREQ=YEARLY;BYDAY=1SU;BYMONTH=11;COUNT=1000", "16010101T020000 FREQ=YEARLY;BYDAY=2SU;BYMONTH=3;COUNT=1000")},
		{"every minute", hostile(4, "16010101T020000 FREQ=YEARLY;BYDAY=SU,MO,TU,WE,TH,FR,SA;BYHOUR="+strings.Join(hours, ",")+";BYMINUTE="+strings.Join(minutes, ","))},
	} {
		t.Run(c.name, func(t *testing.T) {
			start(t).parse(t, c.text)
		})
	}
}
