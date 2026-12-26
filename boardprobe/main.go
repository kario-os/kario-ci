package boardprobe

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const usage = `usage: phone-boardprobe [flags]         probe the board against the SKU's plan
       phone-boardprobe keys [flags]    wait for each key to be pressed once
       phone-boardprobe --show FILE     print a report --json wrote (- for standard input)
Each item is PASS, FAIL, MISSING or SKIP with what it read
(46-qcm6490-checklist.md §1.5). Exit status: 0 when no item is FAIL or
MISSING, 1 when one is, 2 for a wrong flag or plan.
`

// Main is phone-boardprobe.
func Main(args []string, stdout, stderr io.Writer) int {
	keys := len(args) > 0 && args[0] == "keys"
	if keys {
		args = args[1:]
	}
	fs := flag.NewFlagSet("phone-boardprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	planFile := fs.String("plan", PlanFile, "the SKU's plan (tools/sku.py boardprobe <sku>)")
	root := fs.String("root", "/", "where the kernel's files are")
	asJSON := fs.Bool("json", false, "the report as JSON on standard output, the text on standard error")
	noSuspend := fs.Bool("no-suspend", false, "leave out the suspend and resume")
	noAsk := fs.Bool("no-ask", false, "ask no chip on I2C")
	suspendFor := fs.Duration("suspend-for", 5*time.Second, "how long the RTC alarm lets the board sleep")
	skip := fs.String("skip", "", "items to answer SKIP unchecked: ids or patterns (dsp.*), comma-separated")
	fake := fs.Bool("fake", false, "probe a fake board made from --sku's plan, every part working")
	sku := fs.String("sku", "", "the fake board's SKU: "+strings.Join(FakeSKUs(), ", "))
	timeout := fs.Duration("timeout", time.Minute, "keys: how long to wait for the keys")
	show := fs.String("show", "", "print a report --json wrote as text")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "phone-boardprobe: unexpected %q\n", fs.Arg(0))
		fs.Usage()
		return 2
	}
	if *show != "" {
		return showReport(*show, stdout, stderr)
	}
	var env *Env
	var p *Plan
	var err error
	if *fake {
		var f *Fake
		if f, err = fakeBoard(*sku); err != nil {
			fmt.Fprintln(stderr, "phone-boardprobe:", err)
			return 2
		}
		defer os.RemoveAll(f.Dir)
		if keys {
			var all []string
			for _, k := range f.Plan.Keys {
				all = append(all, k.Key)
			}
			if err := f.Press(all...); err != nil {
				fmt.Fprintln(stderr, "phone-boardprobe:", err)
				return 2
			}
		}
		env, p = f.Env(), f.Plan
	} else {
		if p, err = LoadPlan(*planFile); err != nil {
			fmt.Fprintf(stderr, "phone-boardprobe: %v (the development image's phone-sku-boardprobe installs %s)\n", err, PlanFile)
			return 2
		}
		env = &Env{Root: *root, HW: System(*root)}
		if os.Geteuid() != 0 && *root == "/" {
			fmt.Fprintln(stderr, "phone-boardprobe: not root: debugfs, /dev/i2c-*, the input devices and the suspend need root")
		}
	}
	env.Log, env.NoSuspend, env.NoAsk, env.SuspendFor = stderr, *noSuspend, *noAsk, *suspendFor
	if *skip != "" {
		env.Skip = strings.Split(*skip, ",")
	}
	var rep *Report
	if keys {
		rep = Keys(env, p, *timeout, stderr)
	} else {
		rep = Probe(env, p)
	}
	if *asJSON {
		err = rep.WriteJSON(stdout)
		rep.WriteText(stderr)
	} else {
		err = rep.WriteText(stdout)
	}
	if err != nil {
		fmt.Fprintln(stderr, "phone-boardprobe:", err)
		return 2
	}
	if rep.Failed() {
		return 1
	}
	return 0
}

func fakeBoard(sku string) (*Fake, error) {
	if sku == "" {
		return nil, fmt.Errorf("--fake needs --sku: %s", strings.Join(FakeSKUs(), ", "))
	}
	p, err := FakePlan(sku)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "boardprobe-")
	if err != nil {
		return nil, err
	}
	f, err := NewFake(dir, p)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return f, nil
}

func showReport(name string, stdout, stderr io.Writer) int {
	in := io.Reader(os.Stdin)
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			fmt.Fprintln(stderr, "phone-boardprobe:", err)
			return 2
		}
		defer f.Close()
		in = f
	}
	rep, err := ReadReport(in)
	if err != nil {
		fmt.Fprintln(stderr, "phone-boardprobe:", err)
		return 2
	}
	rep.WriteText(stdout)
	if rep.Failed() {
		return 1
	}
	return 0
}
