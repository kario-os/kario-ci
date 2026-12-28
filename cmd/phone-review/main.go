// phone-review is the store's runtime review of a submitted app (package
// appreview, 33-app-guidelines.md §2.1): it installs the package in the
// headless Shell on each form factor, in a sandbox made to hold a hostile
// app (§2.3), drives it with a keyboard robot, records its network, lists
// its native imports, checks its files against malware rules, and writes
// the report with the verdict (reject, flag or clean). The store
// (phone-storesrv -review) runs it for each submission that passes the
// checks.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/appreview"
)

func main() {
	if appreview.IsHelper() {
		appreview.HelperMain()
	}
	exe, _ := os.Executable()
	defPrefix := filepath.Join(filepath.Dir(filepath.Dir(exe)), "usr")
	root := flag.String("root", "", "the store's root key (a .pub file named after the store) the package's developer certificate chains to")
	prefix := flag.String("prefix", defPrefix, "the staged system whose bin/phone-shell runs the app (make build's build/usr)")
	out := flag.String("out", "", "write the report (JSON) here; default standard output")
	devices := flag.String("devices", strings.Join(appreview.Devices, ","), "the form factors to drive it on")
	seconds := flag.Int("seconds", appreview.DefaultSeconds, "how long the robot drives it on each form factor")
	seed := flag.Uint64("seed", 0, "the robot's seed (0: from the clock); the report says which")
	network := flag.String("net", appreview.NetSink, "sink: record and answer nothing; forward: also connect the app's TCP to the real destinations")
	work := flag.String("work", "", "keep the run's files (scripts, the Shell's logs, records, snapshots) here")
	gui := flag.String("gui", "", "a pixel renderer for the screens' snapshots (with -work)")
	rules := flag.String("rules", "", "a directory of the operator's malware rules (*.yar) besides the ones shipped")
	yara := flag.String("yara", "", "the yara program, to run -rules with as well")
	scale := flag.Int("timeout-scale", 1, "multiply the Shell's timeouts (slow hosts)")
	cgroup := flag.String("cgroup", "", "a delegated cgroup v2 directory holding no process, where each review gets a group of its own bounded by -memory and -pids (none: no cgroup, its processes bounded by -pids alone)")
	memory := flag.Int64("memory", appreview.DefaultMemoryMB, "the memory, in MiB, of the review's Shell, its services and the app together (with -cgroup)")
	pids := flag.Int64("pids", appreview.DefaultPids, "the processes and threads of the review's Shell, its services and the app together")
	noNS := flag.Bool("no-namespace", false, "run the Shell unconfined, as this user, the apps given a recording proxy: a developer's own app only, never a submission")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: phone-review -root store.pub -cgroup DIR|none [flags] app.phoneapp")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || *root == "" || *cgroup == "" && !*noNS {
		flag.Usage()
		os.Exit(2)
	}
	if *cgroup == "none" {
		*cgroup = ""
	}
	if *seed == 0 {
		*seed = uint64(time.Now().UnixNano())
	}
	rep, err := appreview.Run(appreview.Options{Package: flag.Arg(0), Root: *root, Prefix: *prefix, Devices: strings.Split(*devices, ","),
		Seconds: *seconds, Seed: *seed, Net: *network, Work: *work, GUI: *gui, RulesDir: *rules, YARA: *yara, Scale: *scale,
		Cgroup: *cgroup, MemoryMB: *memory, Pids: *pids, NoNamespace: *noNS, Log: os.Stderr})
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-review:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "phone-review:", rep.Summary())
	if *out == "" {
		raw, _ := json.MarshalIndent(rep, "", "  ")
		_, err = os.Stdout.Write(append(raw, '\n'))
	} else {
		err = rep.Write(*out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-review:", err)
		os.Exit(1)
	}
}
