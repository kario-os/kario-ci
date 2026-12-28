// phone-lastboot tells how the boot before this one ended and keeps what
// the kernel's pstore saved of it in the Shell's crash store
// (hal/lastboot): phone-lastboot.service runs boot early at every boot and
// shutdown when the system stops; phone-display.service runs
// shell-stopped each time the Shell stops.
//
//	phone-lastboot boot           the boot before's reason (with the PMIC's where the
//	                              kernel logged them), its pstore files kept
//	                              in <state>/crashes/<its boot id>/, pstore emptied;
//	                              the lockup detectors' panics off without a pstore
//	                              backend
//	phone-lastboot shutdown       this boot ended as it should, and to what (a restart,
//	                              a power-off: systemd's job)
//	phone-lastboot shell-stopped  the Shell's stop that systemd took for a failure
//	                              ($SERVICE_RESULT ...) kept in <state>/crashes/shell.json
//	phone-lastboot show           the record and the boots whose files are kept
//	phone-lastboot asked          the shutdown the boot before was shut down to
//	                              (restart, power-off, halt), nothing where it was
//	                              not shut down or there is no record: for
//	                              phone-charger-generator, before boot has run
package lastbootcmd

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/hal/lastboot"
	"github.com/kario-os/kario/statefile"
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	os.Exit(run(os.Args[1:], os.Stdout, lastboot.System()))
}

// shellStopWait: systemd restarts the Shell once shell-stopped exits; a
// write held up longer (a disk that does not answer) is given up.
var shellStopWait = time.Second

func run(args []string, out io.Writer, p lastboot.Paths) int {
	say := func(f string, a ...any) { fmt.Fprintf(out, "phone-lastboot: "+f+"\n", a...) }
	if len(args) == 0 || (args[0] != "boot" && args[0] != "shutdown" && args[0] != "shell-stopped" && args[0] != "show" && args[0] != "asked") {
		say("boot | shutdown | shell-stopped | show | asked")
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet("phone-lastboot "+cmd, flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&p.State, "state-dir", p.State, "the Shell's state directory, where its crash store is")
	fs.StringVar(&p.Pstore, "pstore", p.Pstore, "pstore's file system")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return 2
	}
	switch cmd {
	case "boot":
		lastboot.GuardPanics(p, say)
		r, err := lastboot.Collect(p, time.Now(), say)
		if err != nil {
			say("%v", err)
			return 1
		}
		say("the boot before (%s) ended: %s%s", orUnknown(r.Last.Boot), r.Last.Reason, summary(r.Last))
		if r.Last.Pon != nil {
			say("the PMIC's reasons: %s", r.Last.Pon)
		}
		if r.Last.Instead != "" {
			say("the boot before: %s", r.Last.Headline())
		}
		if r.Last.Dir != "" {
			say("pstore's %s kept in %s", strings.Join(r.Last.Files, ", "), filepath.Join(p.State, lastboot.Dir, r.Last.Dir))
		}
	case "shutdown":
		if err := lastboot.MarkClean(p); err != nil {
			say("%v", err)
			return 1
		}
		if r, _ := lastboot.Read(p.State); r.Ending != "" {
			say("this boot ended as it should: shutting down to %s", words(r.Ending))
		} else {
			say("this boot ended as it should")
		}
	case "shell-stopped":
		type kept struct {
			s   lastboot.ShellStop
			ok  bool
			err error
		}
		done := make(chan kept, 1)
		go func() {
			s, ok, err := lastboot.ShellStopped(p, os.Getenv, time.Now())
			done <- kept{s, ok, err}
		}()
		select {
		case k := <-done:
			switch {
			case k.err != nil:
				say("%v", k.err)
				return 1
			case k.ok:
				say("the Shell stopped: %s (%s %s), kept in %s", k.s.Result, k.s.Code, k.s.Status, filepath.Join(p.State, lastboot.Dir, lastboot.ShellFile))
			}
		case <-time.After(shellStopWait):
			say("the Shell's stop not kept within %s", shellStopWait)
			return 1
		}
	case "show":
		r, ok := lastboot.Read(p.State)
		switch {
		case !ok && lastboot.Locked(p.State):
			say("%s: %v", filepath.Join(p.State, lastboot.Dir), statefile.ErrLocked)
			return 1
		case !ok:
			say("no record in %s", filepath.Join(p.State, lastboot.Dir))
			return 1
		}
		fmt.Fprintf(out, "this boot: %s, shut down: %v", r.Boot, r.Clean)
		if r.Ending != "" {
			fmt.Fprintf(out, " (to %s)", words(r.Ending))
		}
		fmt.Fprintln(out)
		fmt.Fprintf(out, "last restart: %s%s (boot %s, read %s)\n", r.Last.Reason, summary(r.Last), orUnknown(r.Last.Boot), r.Last.Found.Format(time.RFC3339))
		if r.Last.Pon != nil {
			fmt.Fprintf(out, "the PMIC's reasons: %s\n", r.Last.Pon)
		}
		for _, f := range r.Last.Trace {
			fmt.Fprintf(out, "  %s\n", f)
		}
		for _, s := range lastboot.ReadShellStops(p.State) {
			fmt.Fprintf(out, "shell stopped: %s (%s %s) at %s, boot %s\n", s.Result, s.Code, s.Status, s.Time.Format(time.RFC3339), s.Boot)
		}
		for _, d := range lastboot.Kept(p.State) {
			names, _ := filepath.Glob(filepath.Join(p.State, lastboot.Dir, d, "*"))
			for i := range names {
				names[i] = filepath.Base(names[i])
			}
			fmt.Fprintf(out, "kept: %s: %s\n", filepath.Join(p.State, lastboot.Dir, d), strings.Join(names, " "))
		}
	case "asked":
		if a := lastboot.AskedBefore(p); a != "" {
			fmt.Fprintln(out, a)
		}
	}
	return 0
}

func summary(r lastboot.Restart) string {
	var s []string
	if r.Summary != "" {
		s = append(s, r.Summary)
	}
	if r.Watchdog != "" {
		s = append(s, "reset by "+r.Watchdog)
	}
	if r.Cause != "" {
		s = append(s, "cause: "+r.Cause)
	}
	if a := r.AskedWords(); a != "" {
		s = append(s, a)
	}
	if len(s) == 0 {
		return ""
	}
	return " (" + strings.Join(s, "; ") + ")"
}

// words is a shutdown (lastboot.ShutdownRestart ...) after "to".
func words(shutdown string) string { return strings.ReplaceAll(shutdown, "-", " ") }

func orUnknown(boot string) string {
	if boot == "" {
		return "no record"
	}
	return boot
}
