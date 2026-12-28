// Package appreview is the store's runtime review (33-app-guidelines.md
// §2.1): a submitted app installed in the headless Shell on each form
// factor and driven by a keyboard robot (the Shell's review step), with
// every name it looks up and connection it opens recorded, its native
// code's imports listed and its files checked against malware rules;
// then a verdict. An advertising or tracking destination rejects the
// submission; a destination its privacy label does not explain, a crash at
// launch, a permission asked for without a purpose, or a malware rule's
// match puts it in front of a reviewer with the report; a clean run is
// recorded with the submission.
package appreview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/appreview/devrun"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// DeviceEnv names the form factor in the environment of the review's
// Shell and of its apps (the network recorder tells the runs apart by it).
const DeviceEnv = "KARIO_REVIEW_DEVICE"

// Devices are the form factors a review drives the app on, and their
// keypads.
var Devices = []string{"bar-t9", "bar-qwerty", "communicator"}

var keypads = map[string]string{"bar-t9": "t9", "bar-qwerty": "qwerty", "communicator": "qwerty"}

// DefaultSeconds is how long the robot drives the app on each form
// factor.
const DefaultSeconds = 20

// Options of a review.
type Options struct {
	// Package is the submitted .phoneapp; Root its store's root key (a
	// .pub file named after the store).
	Package, Root string
	// Prefix is the staged system (make build's build/usr): its
	// bin/phone-shell runs the app.
	Prefix string
	// Devices to drive it on (default Devices), Seconds on each (default
	// DefaultSeconds), from Seed.
	Devices []string
	Seconds int
	Seed    uint64
	// Net: NetSink (default) or NetForward.
	Net string
	// Work is the directory for the run's files (a temporary one, removed
	// afterwards, when empty).
	Work string
	// GUI: a pixel renderer for the screens' snapshots (empty: text only).
	GUI string
	// Self starts this program again as the sandbox's helper (default:
	// this executable); its main calls HelperMain when IsHelper.
	Self []string
	// RulesDir holds the operator's malware rules (*.yar); YARA is the
	// yara program to run them with too (empty: this package's engine
	// only).
	RulesDir, YARA string
	// Scale multiplies the Shell's timeouts (slow hosts).
	Scale int
	// Cgroup is a delegated cgroup v2 directory that holds no process:
	// each review gets a group of its own in it, bounded to MemoryMB
	// (default DefaultMemoryMB) and Pids processes and threads (default
	// DefaultPids). Empty, the review has no cgroup and only the
	// processes are bounded (RLIMIT_NPROC).
	Cgroup   string
	MemoryMB int64
	Pids     int64
	// NoNamespace runs the Shell without the sandbox, as the runner's
	// user, the apps given a recording proxy: a developer's own app only,
	// never a submission.
	NoNamespace bool
	Log         io.Writer
}

// The verdicts.
const (
	Reject = "reject"
	Flag   = "flag"
	Clean  = "clean"
)

// The reasons' kinds.
const (
	KindAds          = "ads"
	KindTracking     = "tracking"
	KindUnexplained  = "destination not in the privacy label"
	KindLaunchCrash  = "crash at launch"
	KindNoPurpose    = "permission without a purpose"
	KindMalware      = "malware rule"
	KindInstall      = "does not install"
	KindReviewFailed = "review did not run"
)

// Report is a review's outcome and what it saw.
type Report struct {
	App     string    `json:"app"`
	Version string    `json:"version"`
	SHA256  string    `json:"sha256"`
	Started time.Time `json:"started"`
	MS      int64     `json:"ms"`
	// Verdict is Reject, Flag or Clean; Reasons say why.
	Verdict string   `json:"verdict"`
	Reasons []Reason `json:"reasons,omitempty"`
	Network Network  `json:"network"`
	// Destinations are the app's, put together by name (or address).
	Destinations []Destination `json:"destinations,omitempty"`
	Devices      []devrun.Run  `json:"devices"`
	Shells       []runResult   `json:"shells"`
	Native       []Native      `json:"native,omitempty"`
	Malware      []Match       `json:"malware,omitempty"`
	// RulesSkipped are the malware rules this engine cannot run.
	RulesSkipped []string `json:"rules_skipped,omitempty"`
	// Sandbox is what held the Shell and the app; none without it
	// (Options.NoNamespace, or a host that cannot give it).
	Sandbox *Sandbox `json:"sandbox,omitempty"`
	Cost    Cost     `json:"cost"`
	Errors  []string `json:"errors,omitempty"`
}

// Sandbox is what confined a review's Shell, its services and the app:
// Layers (the namespaces, the uid, no_new_privs, the limits, Landlock and
// its ABI, seccomp, the cgroup), UID the host's uid they ran as, and the
// cgroup's limits (bytes, processes and threads) and the most of them
// used.
type Sandbox struct {
	Layers     []string `json:"layers"`
	UID        int      `json:"uid"`
	MemoryMax  int64    `json:"memory_max,omitempty"`
	PidsMax    int64    `json:"pids_max,omitempty"`
	MemoryPeak int64    `json:"memory_peak,omitempty"`
	PidsPeak   int64    `json:"pids_peak,omitempty"`
}

// Reason is a verdict's ground.
type Reason struct {
	Verdict  string   `json:"verdict"`
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Evidence []string `json:"evidence,omitempty"`
}

// Network is how the network was recorded.
type Network struct {
	// Isolation: "namespace" (the sandbox's: every connection seen),
	// "proxy" (unconfined, asked for: those that use https_proxy) or
	// "none" (the sandbox could not be had: the review did not run); Why
	// it is not the namespace; Notes what it could not do.
	Isolation string   `json:"isolation"`
	Why       string   `json:"why,omitempty"`
	Mode      string   `json:"mode"`
	Resolvers []string `json:"resolvers,omitempty"`
	Ports     []uint16 `json:"ports,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	// Contacts are the app's, those no process could be found for among
	// them; Others counts the system's; Dropped those past the limit.
	Contacts []Contact `json:"contacts,omitempty"`
	Others   int       `json:"others"`
	Dropped  int       `json:"dropped,omitempty"`
}

// Destination is a name (or an address) the app contacted.
type Destination struct {
	Host    string   `json:"host,omitempty"`
	Addrs   []string `json:"addrs,omitempty"`
	Protos  []string `json:"protos"`
	Devices []string `json:"devices,omitempty"`
	Count   int      `json:"count"`
	Out     int64    `json:"out,omitempty"`
	In      int64    `json:"in,omitempty"`
	First   int64    `json:"first_ms"`
	// List, Kind and Match: the advertising and tracking list's entry,
	// its kind and the domain of it that matched.
	List  string `json:"list,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Match string `json:"match,omitempty"`
	// Explained says how the privacy label accounts for it; empty, it
	// does not.
	Explained string `json:"explained,omitempty"`
}

// Cost is what the review took of the host.
type Cost struct {
	WallMS int64 `json:"wall_ms"`
	// CPUMS: the shells', their services' and apps' CPU time (with the
	// namespace's recorder, when there is one); MaxRSSKB the largest of
	// their resident sizes.
	CPUMS    int64 `json:"cpu_ms"`
	MaxRSSKB int64 `json:"max_rss_kb"`
}

// shellRun is a phone-shell's run: Log is where its output goes and
// Record where its record ends up, in the work directory.
type shellRun struct {
	Device      string
	Args, Env   []string
	Log, Record string
	TimeoutMS   int64
}

// runResult is a phone-shell's run.
type runResult struct {
	Device   string `json:"device"`
	Exit     string `json:"exit,omitempty"`
	MS       int64  `json:"ms"`
	CPUMS    int64  `json:"cpu_ms"`
	MaxRSSKB int64  `json:"max_rss_kb"`
}

func (s shellRun) exec(prep func(*exec.Cmd)) runResult {
	res := runResult{Device: s.Device}
	cmd := exec.Command(s.Args[0], s.Args[1:]...)
	cmd.Env = s.Env
	logf, err := os.Create(s.Log)
	if err != nil {
		res.Exit = err.Error()
		return res
	}
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	if prep != nil {
		prep(cmd)
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		res.Exit = err.Error()
		return res
	}
	pid := cmd.Process.Pid
	timer := time.AfterFunc(time.Duration(s.TimeoutMS)*time.Millisecond, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	err = cmd.Wait()
	timedOut := !timer.Stop()
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	res.MS = time.Since(start).Milliseconds()
	if err != nil {
		res.Exit = err.Error()
	}
	if timedOut {
		res.Exit = fmt.Sprintf("killed after %d ms", s.TimeoutMS)
	}
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		res.CPUMS = (time.Duration(ru.Utime.Nano()) + time.Duration(ru.Stime.Nano())).Milliseconds()
		res.MaxRSSKB = ru.Maxrss
	}
	return res
}

// Run reviews a package.
func Run(o Options) (*Report, error) {
	start := time.Now()
	rep := &Report{Started: start.UTC()}
	if len(o.Devices) == 0 {
		o.Devices = Devices
	}
	if o.Seconds <= 0 {
		o.Seconds = DefaultSeconds
	}
	o.Scale = max(1, o.Scale)
	if o.MemoryMB <= 0 {
		o.MemoryMB = DefaultMemoryMB
	}
	if o.Pids <= 0 {
		o.Pids = DefaultPids
	}
	if o.Net == "" {
		o.Net = NetSink
	}
	if o.Net != NetSink && o.Net != NetForward {
		return nil, fmt.Errorf("network mode %q: %s or %s", o.Net, NetSink, NetForward)
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
	for _, d := range o.Devices {
		if keypads[d] == "" {
			return nil, fmt.Errorf("form factor %q: one of %s", d, strings.Join(Devices, ", "))
		}
	}
	raw, err := os.ReadFile(o.Package)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	rep.SHA256 = hex.EncodeToString(sum[:])
	p, err := pkg.Open(raw, pkg.LoadRoots(filepath.Dir(o.Root)))
	if err != nil {
		return nil, fmt.Errorf("the package: %w", err)
	}
	rep.App, rep.Version = p.ID, p.Version
	var m manifest
	if err := json.Unmarshal(p.Manifest, &m); err != nil {
		return nil, fmt.Errorf("the manifest: %w", err)
	}
	if o.Prefix, err = filepath.Abs(o.Prefix); err != nil {
		return nil, err
	}
	if o.Work == "" {
		if o.Work, err = os.MkdirTemp("", "kario-review-"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(o.Work)
	} else if err := os.MkdirAll(o.Work, 0o700); err != nil {
		return nil, err
	} else if o.Work, err = filepath.Abs(o.Work); err != nil {
		return nil, err
	}
	// The script's words are split at spaces: the Shell reads copies, in
	// the work directory's in, which the sandbox's Shell (another user)
	// reads and cannot write; it writes its records in out.
	root, err := os.ReadFile(o.Root)
	if err != nil {
		return nil, err
	}
	in := filepath.Join(o.Work, "in")
	o.Package, o.Root = filepath.Join(in, "submission.phoneapp"), filepath.Join(in, "roots", filepath.Base(o.Root))
	for _, d := range []string{filepath.Dir(o.Root), filepath.Join(o.Work, "out")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	for _, d := range []string{in, filepath.Dir(o.Root)} {
		if err := os.Chmod(d, 0o755); err != nil {
			return nil, err
		}
	}
	if err := writeIn(o.Package, raw); err != nil {
		return nil, err
	}
	if err := writeIn(o.Root, root); err != nil {
		return nil, err
	}
	rep.Native = NativeFiles(p.Data)
	rules, skipped, err := Rules(o.RulesDir)
	if err != nil {
		return nil, err
	}
	rep.RulesSkipped = skipped
	rep.Malware = Scan(rules, p.Data)
	if o.YARA != "" {
		found, err := yaraFiles(o, p.Data)
		if err != nil {
			rep.Errors = append(rep.Errors, "yara: "+err.Error())
		}
		rep.Malware = append(rep.Malware, found...)
	}
	contacts := rep.drive(o)
	rep.network(contacts, m)
	rep.verdict(m)
	rep.Cost.WallMS = time.Since(start).Milliseconds()
	rep.MS = rep.Cost.WallMS
	return rep, nil
}

// writeIn writes a file of the work directory's in, which the sandbox's
// Shell reads whatever the umask.
func writeIn(path string, raw []byte) error {
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

// manifest is what the review reads of the app's manifest.
type manifest struct {
	ID          string            `json:"id"`
	Permissions []string          `json:"permissions"`
	Purposes    map[string]string `json:"purposes"`
	Privacy     *ui.Privacy       `json:"privacy"`
}

func yaraFiles(o Options, files map[string][]byte) ([]Match, error) {
	dir := filepath.Join(o.Work, "unpacked")
	for name, raw := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if !strings.HasPrefix(path, dir+string(filepath.Separator)) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			return nil, err
		}
	}
	return yaraProgram(o.YARA, o.RulesDir, dir, 2*time.Minute)
}

// drive runs the Shell on each form factor in the review's sandbox (or,
// asked to, unconfined behind the recording proxy) and gives the contacts
// recorded. Without the sandbox the review does not run.
func (rep *Report) drive(o Options) []Contact {
	boxed := !o.NoNamespace
	in, out := filepath.Join(o.Work, "in"), filepath.Join(o.Work, "out")
	// at is where the Shell finds a file of the work directory's in or out.
	at := func(dir, name string) string {
		if boxed {
			return path.Join(boxDir, filepath.Base(dir), name)
		}
		return filepath.Join(dir, name)
	}
	pkgAt, rootAt := at(in, "submission.phoneapp"), at(in, path.Join("roots", filepath.Base(o.Root)))
	var runs []shellRun
	for i, d := range o.Devices {
		record := filepath.Join(out, d+".json")
		_ = os.Remove(record)
		body := fmt.Sprintf("== review %s\nreview %s %s %s %d %d\n", d, pkgAt, rootAt, at(out, d+".json"), o.Seconds, o.Seed+uint64(i))
		if err := writeIn(filepath.Join(in, d+".script"), []byte(body)); err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			return nil
		}
		args := []string{filepath.Join(o.Prefix, "bin", "phone-shell"), "--prefix", o.Prefix, "--script", at(in, d+".script"),
			"--device", d, "--keypad", keypads[d], "--timeout-scale", strconv.Itoa(o.Scale), "--app-env", DeviceEnv + "=" + d}
		if o.GUI != "" {
			args = append(args, "--gui", o.GUI, "--pixel-dir", at(out, d+"-png"))
		}
		env := append(os.Environ(), DeviceEnv+"="+d)
		if boxed {
			env = boxEnv(o.Prefix, d)
		}
		runs = append(runs, shellRun{Device: d, Args: args, Env: env, Log: filepath.Join(o.Work, d+".log"), Record: record,
			TimeoutMS: int64(o.Seconds*o.Scale)*1000 + 120_000*int64(o.Scale)})
	}
	rep.Network.Mode = o.Net
	if boxed {
		return rep.boxed(o, runs)
	}
	rep.Network.Isolation, rep.Network.Why = "proxy", "unconfined, as asked (no namespace)"
	fmt.Fprintln(o.Log, "appreview: unconfined, as asked: apps get a recording proxy")
	var up dialer
	if o.Net == NetForward {
		up = netDial
	}
	rec := newRecorder(procOwner, up)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		rep.Errors = append(rep.Errors, err.Error())
		return nil
	}
	go rec.serveProxy(l)
	proxy := "http://" + l.Addr().String()
	for _, r := range runs {
		r.Args = append(r.Args, "--app-env", "https_proxy="+proxy, "--app-env", "http_proxy="+proxy,
			"--app-env", "HTTPS_PROXY="+proxy, "--app-env", "HTTP_PROXY="+proxy, "--app-env", "no_proxy=localhost,127.0.0.1,::1")
		rep.Shells = append(rep.Shells, r.exec(nil))
	}
	_ = l.Close()
	var contacts []Contact
	contacts, rep.Network.Dropped = rec.Contacts()
	rep.devices(runs)
	return contacts
}

// boxed runs the shells in the review's sandbox (box_linux.go), in a
// cgroup of their own when Options name where.
func (rep *Report) boxed(o Options, runs []shellRun) []Contact {
	failed := func(err error) []Contact {
		rep.Network.Isolation, rep.Network.Why = "none", err.Error()
		rep.Errors = append(rep.Errors, "the review's sandbox: "+err.Error())
		fmt.Fprintln(o.Log, "appreview: no sandbox, so no review:", err)
		return nil
	}
	self := o.Self
	if len(self) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return failed(err)
		}
		self = []string{exe}
	}
	exe, err := filepath.EvalSymlinks(self[0])
	if err != nil {
		return failed(err)
	}
	code := []string{o.Prefix}
	for _, p := range []string{filepath.Join(o.Prefix, "bin", "phone-shell"), exe, o.GUI} {
		if p == "" {
			continue
		}
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			return failed(err)
		}
		if !slices.ContainsFunc(code, func(c string) bool { return r == c || strings.HasPrefix(r, c+"/") }) {
			code = append(code, r)
		}
	}
	var cg *cgroup
	if o.Cgroup != "" {
		if cg, err = newCgroup(o.Cgroup, o.MemoryMB<<20, o.Pids); err != nil {
			return failed(err)
		}
	}
	var total time.Duration
	for _, r := range runs {
		total += time.Duration(r.TimeoutMS) * time.Millisecond
	}
	spec := helperSpec{Net: o.Net, Runs: runs, Self: exe, Code: code, In: filepath.Join(o.Work, "in"), Out: filepath.Join(o.Work, "out"), Pids: o.Pids}
	res, err := namespaced(spec, self, o.Work, total+time.Minute, cg)
	sb := &Sandbox{Layers: res.Layers, UID: res.UID}
	if cg != nil {
		sb.Layers = append(sb.Layers, "cgroup")
		sb.MemoryMax, sb.PidsMax = cg.memory, cg.pids
		sb.MemoryPeak, sb.PidsPeak = cg.remove()
	}
	if err != nil {
		return failed(err)
	}
	rep.Sandbox = sb
	rep.Network.Isolation, rep.Network.Resolvers, rep.Network.Ports, rep.Network.Notes = "namespace", res.Resolvers, res.Ports, res.Notes
	rep.Network.Dropped = res.Dropped
	rep.Shells = res.Runs
	if res.Error != "" {
		rep.Errors = append(rep.Errors, res.Error)
	}
	rep.devices(runs)
	rep.Cost.CPUMS, rep.Cost.MaxRSSKB = max(rep.Cost.CPUMS, res.CPUMS), max(rep.Cost.MaxRSSKB, res.MaxRSSKB)
	return res.Contacts
}

// boxEnv is the sandbox's Shell's environment: none of the runner's but
// its language and time zone.
func boxEnv(prefix, device string) []string {
	env := []string{"PATH=" + filepath.Join(prefix, "bin") + ":/usr/local/bin:/usr/bin:/bin", "HOME=" + path.Join(boxDir, "home"),
		"TMPDIR=" + path.Join(boxDir, "tmp"), DeviceEnv + "=" + device}
	for _, k := range []string{"LANG", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "TZ", "PHONE_LANG"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// devices reads what each form factor's run wrote.
func (rep *Report) devices(runs []shellRun) {
	for i, r := range runs {
		raw, err := os.ReadFile(r.Record)
		if err != nil {
			why := "no record"
			if i < len(rep.Shells) && rep.Shells[i].Exit != "" {
				why = rep.Shells[i].Exit
			}
			log, _ := os.ReadFile(r.Log)
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: the Shell wrote no record (%s): %s", r.Device, why, tail(string(log), 600)))
			continue
		}
		var run devrun.Run
		if err := json.Unmarshal(raw, &run); err != nil {
			rep.Errors = append(rep.Errors, fmt.Sprintf("%s: %v", r.Device, err))
			continue
		}
		run.Device = r.Device
		rep.Devices = append(rep.Devices, run)
	}
	for _, s := range rep.Shells {
		rep.Cost.CPUMS += s.CPUMS
		rep.Cost.MaxRSSKB = max(rep.Cost.MaxRSSKB, s.MaxRSSKB)
	}
}

// Write writes the report as JSON.
func (rep *Report) Write(path string) error {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return statefile.Write(path, append(raw, '\n'), 0o600)
}

// Summary is the report in a few lines, for logs and the queue.
func (rep *Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %s", rep.App, rep.Version, rep.Verdict)
	for _, r := range rep.Reasons {
		fmt.Fprintf(&b, "; %s: %s", r.Kind, r.Text)
	}
	return b.String()
}

func uniqueAdd(list []string, s string) []string {
	if s == "" || slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}
