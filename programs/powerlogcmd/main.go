// phone-powerlog turns the Shell's power log (hal/powerlog, 28-battery.md
// §5.1) into tables: where a night's time and battery went, what woke the
// phone and what kept it awake.
//
//	phone-powerlog report [-since TIME] [-until TIME] [-state-dir DIR] [-sku FILE] [FILE...]
//	phone-powerlog standby [-hours N] [-until TIME] [-state-dir DIR] [-sku FILE] [FILE...]
//
// TIME is @<unix seconds> (date +%s), RFC 3339 or HH:MM (the last one
// before now). Without FILE it reads the log in the state directory (the
// one kept before it started over first). standby is the standby report's
// part from the log (phone-dev standby-report adds the kernel's counters
// and the Shell's now): the N hours up to -until, by default to the log's
// last line. Where the SKU's sku.json (-sku, the phone's own by default)
// names its battery, both end with the time on battery with the screen
// off measured against its budget (28-battery.md §13.4). It runs on a
// computer too, on a log copied off the phone (kario device pull, a bug
// report's or a standby report's power.jsonl) and the phone's sku.json.
package powerlogcmd

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/devctl"
	"github.com/kario-os/kario/hal/powerlog"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now())) }

const usage = "report [-since TIME] [-until TIME] [-state-dir DIR] [-sku FILE] [FILE...] | standby [-hours N] [-until TIME] [-state-dir DIR] [-sku FILE] [FILE...]"

func run(args []string, out, errOut io.Writer, now time.Time) int {
	say := func(f string, a ...any) { fmt.Fprintf(errOut, "phone-powerlog: "+f+"\n", a...) }
	if len(args) == 0 || args[0] != "report" && args[0] != "standby" {
		say("%s", usage)
		return 2
	}
	standby := args[0] == "standby"
	fs := flag.NewFlagSet("phone-powerlog "+args[0], flag.ContinueOnError)
	fs.SetOutput(errOut)
	var since *string
	var hours *int
	if standby {
		hours = fs.Int("hours", devctl.StandbyHours, "how many hours up to -until")
	} else {
		since = fs.String("since", "", "from this time: @<unix seconds>, RFC 3339 or HH:MM")
	}
	until := fs.String("until", "", "to this time")
	stateDir := fs.String("state-dir", "/var/lib/phone", "the Shell's state directory, where the log is")
	skuFile := fs.String("sku", powerlog.SKUFile, "the SKU's sku.json, whose battery the budget is measured against")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if standby && (*hours < 1 || *hours > devctl.MaxStandbyHours) {
		say("-hours: %d is not between 1 and %d", *hours, devctl.MaxStandbyHours)
		return 2
	}
	var from, to time.Time
	type when struct {
		arg string
		at  *time.Time
	}
	times := []when{{*until, &to}}
	if !standby {
		times = append(times, when{*since, &from})
	}
	for _, t := range times {
		if t.arg == "" {
			continue
		}
		at, err := parseTime(t.arg, now)
		if err != nil {
			say("%v", err)
			return 2
		}
		*t.at = at
	}
	files := fs.Args()
	if len(files) == 0 {
		p := filepath.Join(*stateDir, powerlog.Name)
		files = []string{p + ".1", p}
	}
	recs, bad, err := powerlog.ReadFiles(files...)
	if err != nil {
		say("%v", err)
		return 1
	}
	sku, battery, err := powerlog.LoadBattery(*skuFile)
	if err != nil {
		say("%v", err)
		return 1
	}
	if standby {
		if to.IsZero() && len(recs) > 0 {
			to = recs[len(recs)-1].T
		}
		if to.IsZero() {
			to = now
		}
		from = to.Add(-time.Duration(*hours) * time.Hour)
		err = powerlog.Standby(out, recs, from, to, nil)
	} else {
		err = powerlog.Report(out, recs, from, to)
	}
	if err == nil && battery != nil {
		fmt.Fprintln(out)
		err = powerlog.Budget(out, recs, from, to, sku, *battery)
	}
	if err != nil {
		say("%v", err)
		return 1
	}
	if bad > 0 {
		fmt.Fprintf(out, "Lines that did not parse (cut short when the power went): %d\n", bad)
	}
	return 0
}

func parseTime(s string, now time.Time) (time.Time, error) {
	if sec, ok := strings.CutPrefix(s, "@"); ok {
		n, err := strconv.ParseInt(sec, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("%q: not @<unix seconds>", s)
		}
		return time.Unix(n, 0), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	hm, err := time.ParseInLocation("15:04", s, now.Location())
	if err != nil {
		return time.Time{}, fmt.Errorf("%q: not @<unix seconds>, RFC 3339 or HH:MM", s)
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
	if t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	return t, nil
}
