package shellcmd

import (
	"encoding/json"
	"log"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// fakeServices writes stand-ins for the services into a bin directory:
// each script gets the run directory as its second argument, as the real
// ones do (--run-dir DIR).
func fakeServices(t *testing.T, scripts map[string]string) (bin, run, state string) {
	t.Helper()
	root := t.TempDir()
	bin, run, state = filepath.Join(root, "bin"), filepath.Join(root, "run"), filepath.Join(root, "state")
	for _, d := range []string{bin, run, state} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	serve := func(socks ...string) string {
		var touch []string
		for _, s := range socks {
			touch = append(touch, `"$2/`+s+`"`)
		}
		return "touch " + strings.Join(touch, " ") + "\nexec sleep 60\n"
	}
	all := map[string]string{
		"phone-mediad":    serve(svc.MediadSock, svc.MediadFramesSock),
		"phone-keystored": serve(svc.KeystoredSock),
	}
	for name, body := range scripts {
		all[name] = body
	}
	for name, body := range all {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin, run, state
}

func runs(t *testing.T, run, name string) int {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join(run, name+".runs"))
	return strings.Count(string(raw), "\n")
}

// A service that exits with status 0 before its socket appears has nothing
// to serve on this board (phone-nfcd without an NFC controller): it is not
// started again and the Shell does not wait for it.
func TestADeclinedServiceStaysDown(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-nfcd": "echo run >> \"$2/phone-nfcd.runs\"\necho 'this board has no NFC controller' >&2\nexit 0\n",
	})
	t0 := time.Now()
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	if d := time.Since(t0); d > 2*time.Second {
		t.Errorf("the services took %v: waited for the declined one's socket", d)
	}
	time.Sleep(2500 * time.Millisecond)
	if n := runs(t, run, "phone-nfcd"); n != 1 || !s.hasDeclined("phone-nfcd") {
		t.Errorf("phone-nfcd ran %d times, declined %v", n, s.hasDeclined("phone-nfcd"))
	}
}

// The Shell's own keystored is a scratch device's (the selftest's, also on
// a 6T whose bootloader is unlocked): it takes no boot state from the
// command line, so the run's payment cases see a trusted device.
func TestOwnKeystoredHasNoBootState(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-keystored": "printf '%s\\n' \"$@\" > \"$2/phone-keystored.args\"\ntouch \"$2/" + svc.KeystoredSock + "\"\nexec sleep 60\n",
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	raw, err := os.ReadFile(filepath.Join(run, "phone-keystored.args"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if i := slices.Index(args, "--cmdline"); i < 0 || i+1 >= len(args) || args[i+1] != "" {
		t.Fatalf("phone-keystored %q: not --cmdline \"\"", args)
	}
}

// flagValue is what follows flag in args, "" where it is not there.
func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// The payment app's server (phone-paysrv, which kario-os/feiqian installs)
// starts where it is installed: on a port of its own, its ledger beside the
// run, trusting the device's root, pushing through the Shell's gateways
// with their certificate pinned, as the chat and store servers do; apps get
// the address it wrote. It was given no gateway before 2026-12-25, and in
// a selftest pushed nothing (feiqian's refund to an open wallet).
func TestPaysrvStartsWhereInstalled(t *testing.T) {
	t.Setenv(ui.EnvPayServer, "")
	recording := func(name, url string) string {
		return "printf '%s\\n' \"$@\" > \"$(dirname \"$4\")/" + name + ".args\"\n" +
			"echo " + url + " > \"$4.tmp\" && mv \"$4.tmp\" \"$4\"\nexec sleep 60\n"
	}
	bin, run, state := fakeServices(t, map[string]string{
		"phone-paysrv":   recording("phone-paysrv", "http://127.0.0.1:40123"),
		"phone-chatsrv":  recording("phone-chatsrv", "http://127.0.0.1:40124"),
		"phone-storesrv": recording("phone-storesrv", "http://127.0.0.1:40125"),
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	args := func(name string) []string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(run, name+".args"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	gateways := filepath.Join(run, svc.PushgwAddr) + "," + filepath.Join(run, svc.PushgwBAddr)
	cert := flagValue(args("phone-chatsrv"), "--gateway-cert")
	if _, err := os.Stat(cert); err != nil {
		t.Fatalf("the gateways' certificate %q, which the chat server pins: %v", cert, err)
	}
	for _, name := range []string{"phone-chatsrv", "phone-storesrv"} {
		a := args(name)
		if f, c := flagValue(a, "--gateway-file"), flagValue(a, "--gateway-cert"); f != gateways || c != cert {
			t.Errorf("%s pushes through %q pinning %q, want %q pinning %q", name, f, c, gateways, cert)
		}
	}
	want := []string{"--listen", "127.0.0.1:0", "--addr-file", filepath.Join(run, svc.PaysrvAddr),
		"--state", filepath.Join(filepath.Dir(run), "paysrv"), "--trust-root", filepath.Join(state, "factory", "root.pub"),
		"--gateway-file", gateways, "--gateway-cert", cert}
	if got := args("phone-paysrv"); !slices.Equal(got, want) {
		t.Errorf("phone-paysrv %q, want %q", got, want)
	}
	if env := appEnv(run, 1, false); !slices.Contains(env, ui.EnvPayServer+"=http://127.0.0.1:40123") {
		t.Errorf("apps get %q", env)
	}
}

// A server's address file counts once it holds the address: apps get what
// it held when the services came up, for the whole run. phone-storesrv
// made its file and wrote the address after; a Shell that looked in
// between gave apps no store, and the store app said it had no backend
// while the backend served (the pixel selftest's #part store, 2026-12-13).
func TestAppsGetAnAddressWrittenLate(t *testing.T) {
	t.Setenv(ui.EnvStoreServer, "")
	bin, run, state := fakeServices(t, map[string]string{
		"phone-storesrv": ": > \"$4\"\nsleep 1\necho http://127.0.0.1:40125 > \"$4\"\nexec sleep 60\n",
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	if env := appEnv(run, 1, false); !slices.Contains(env, ui.EnvStoreServer+"=http://127.0.0.1:40125") {
		t.Errorf("apps get %q", env)
	}
}

// Where phone-paysrv is not installed (kario's own tree, an image without
// the payment app) nothing starts for it, and the address an earlier run
// left in the run directory does not reach apps.
func TestNoPaysrvWhereNotInstalled(t *testing.T) {
	t.Setenv(ui.EnvPayServer, "")
	bin, run, state := fakeServices(t, nil)
	if err := os.WriteFile(filepath.Join(run, svc.PaysrvAddr), []byte("http://127.0.0.1:40999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	s.mu.Lock()
	n := s.starts["phone-paysrv"]
	s.mu.Unlock()
	if n != 0 {
		t.Errorf("phone-paysrv started %d times", n)
	}
	if env := strings.Join(appEnv(run, 1, false), " "); strings.Contains(env, ui.EnvPayServer) {
		t.Errorf("apps get %q", env)
	}
}

// The chat sample's server is also the demo merchant: its signing key in
// its data beside the run, as the store backend's is, and its registry the
// merchants file in the pay sample's data directory, which that app reads
// as the merchants its simulated server knows.
func TestChatsrvIsTheDemoMerchant(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-chatsrv": "printf '%s\\n' \"$@\" > \"$(dirname \"$4\")/phone-chatsrv.args\"\n" +
			"echo http://127.0.0.1:40124 > \"$4.tmp\" && mv \"$4.tmp\" \"$4\"\nexec sleep 60\n",
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	raw, err := os.ReadFile(filepath.Join(run, "phone-chatsrv.args"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	for flag, want := range map[string]string{
		"--merchant-dir":      filepath.Join(filepath.Dir(run), "chatsrv"),
		"--merchant-registry": filepath.Join(state, "apps", "com.example.pay", "merchants.json"),
	} {
		if i := slices.Index(args, flag); i < 0 || i+1 >= len(args) || args[i+1] != want {
			t.Errorf("phone-chatsrv %q: %s is not %s", args, flag, want)
		}
	}
}

// A service slow to start under emulation (several emulators on a busy
// machine) is waited for by the run's timeout scale: phone-mediad's socket
// 3.5 seconds after its start failed QEMU's whole run at once (2026-11-25,
// two emulated processors). One still running is waited for up to
// socketWaitMax, and then named as still running.
func TestServiceSocketWaitScales(t *testing.T) {
	defer func(w, m time.Duration) { socketWait, socketWaitMax = w, m }(socketWait, socketWaitMax)
	socketWait, socketWaitMax = 200*time.Millisecond, time.Second
	slow := "echo 'phone-mediad: probing cameras'\nsleep 2\ntouch \"$2/" + svc.MediadSock + "\" \"$2/" + svc.MediadFramesSock + "\"\nexec sleep 60\n"
	bin, run, state := fakeServices(t, map[string]string{"phone-mediad": slow})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err == nil {
		s.stop()
		t.Fatal("a socket 2 s late was waited for past socketWaitMax at scale 1")
	}
	for _, want := range []string{"phone-mediad: its socket " + filepath.Join(run, svc.MediadSock), "it is still running (pid ",
		"the end of its log " + filepath.Join(run, "phone-mediad.log") + ":\n  phone-mediad: probing cameras"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err)
		}
	}
	bin, run, state = fakeServices(t, map[string]string{"phone-mediad": slow})
	s, err = startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 4)
	if err != nil {
		t.Fatalf("at scale 4: %v", err)
	}
	s.stop()
}

// A service still starting when socketWait is up is waited for while its
// process runs: in release chain r100's make test (2026-11-30, every
// package's tests at once) phone-keystored had not served 3 s after the
// socket before it, and TestRunNativeApp's Shell gave up.
func TestAStartingServiceIsWaitedFor(t *testing.T) {
	slow := "sleep 4\ntouch \"$2/" + svc.KeystoredSock + "\"\nexec sleep 60\n"
	bin, run, state := fakeServices(t, map[string]string{"phone-keystored": slow})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatalf("a service still running, its socket 4 s late: %v", err)
	}
	s.stop()
}

// A service that does not come up is named with how it ended and the end
// of what it wrote to its log in this run, not what an earlier run left in
// the same log.
func TestAFailedServiceSaysWhy(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-keystored": "echo 'phone-keystored: open state/keystore/device.key: permission denied' >&2\nexit 3\n",
	})
	if err := os.WriteFile(filepath.Join(run, "phone-keystored.log"), []byte("phone-keystored: state in an earlier run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err == nil {
		s.stop()
		t.Fatal("a service that exits at once came up")
	}
	t.Log(err)
	for _, want := range []string{"phone-keystored: its socket " + filepath.Join(run, svc.KeystoredSock), "it exited (exit status 3",
		"the end of its log " + filepath.Join(run, "phone-keystored.log") + ":\n  phone-keystored: open state/keystore/device.key: permission denied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err)
		}
	}
	if strings.Contains(err.Error(), "earlier run") {
		t.Errorf("an earlier run's log in %q", err)
	}
}

// The Shell's own audiod plays and sets the card up as it is told: the
// board's PCM and UCM set-up on a phone whose SKU names them (privateAudio).
func TestPrivateAudiodSink(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-audiod": "echo \"$*\" > \"$2/phone-audiod.args\"\ntouch \"$2/" + svc.AudiodSock + "\"\nexec sleep 60\n",
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "alsa:plughw:0,2", "--ucm-card", "hw:0", "--ucm-verb", "HiFi"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	raw, _ := os.ReadFile(filepath.Join(run, "phone-audiod.args"))
	if got, want := strings.TrimSpace(string(raw)), "--run-dir "+run+" --sink alsa:plughw:0,2 --ucm-card hw:0 --ucm-verb HiFi"; got != want {
		t.Errorf("phone-audiod %q, want %q", got, want)
	}
}

// --service-goroutines: a line for each Go service that answers on its
// socket in the run directory; one that does not answer, or is not there,
// has none.
func TestServiceGoroutines(t *testing.T) {
	run := t.TempDir()
	for _, sock := range []string{svc.SmsdSock, svc.ImedSock} {
		go func() {
			_ = wire.Serve(filepath.Join(run, sock), func(string, json.RawMessage) (any, error) { return nil, nil })
		}()
	}
	silent, err := net.Listen("unix", filepath.Join(run, svc.AudiodSock))
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	for _, sock := range []string{svc.SmsdSock, svc.ImedSock} {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(run, sock)); err == nil {
				break
			}
		}
	}
	var out strings.Builder
	printServiceGoroutines(run, &out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines %q, want one for each of the two services answering", out.String())
	}
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) != 2 || f[0] != strconv.Itoa(os.Getpid()) {
			t.Fatalf("line %q, want \"%d <goroutines>\"", l, os.Getpid())
		}
		if n, err := strconv.Atoi(f[1]); err != nil || n < 1 {
			t.Fatalf("line %q: goroutines", l)
		}
	}
}

// --keep-going after an in-place restart: the services an earlier image of
// the process started are its children, and the start over ends them.
func TestStopChildren(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopChildren()
	if err := syscall.Kill(cmd.Process.Pid, 0); err == nil {
		_ = cmd.Process.Kill()
		t.Fatal("the child still runs")
	}
}

// The services stopped while one waits to be started again (a service that
// failed to come up stops the rest): the next process is not left running,
// and stop did not wait for it.
func TestStopInARestartPause(t *testing.T) {
	bin, run, state := fakeServices(t, map[string]string{
		"phone-smsd": "echo run >> \"$2/phone-smsd.runs\"\n" +
			"if [ \"$(wc -l < \"$2/phone-smsd.runs\")\" -eq 1 ]; then touch \"$2/" + svc.SmsdSock + "\"; exit 1; fi\nexec sleep 60\n",
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); s.running("phone-smsd") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	stopped := make(chan bool)
	go func() {
		s.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop waited for the service started again in its pause")
	}
	if n := runs(t, run, "phone-smsd"); n > 2 || s.running("phone-smsd") {
		t.Errorf("phone-smsd ran %d times, running %v", n, s.running("phone-smsd"))
	}
}

// unitOOMScores is the place of each of meta-phone's units for the kernel's
// OOM killer (its last OOMScoreAdjust), by the unit's name without .service.
func unitOOMScores(t *testing.T) map[string]int {
	t.Helper()
	units, err := filepath.Glob("../../yocto/meta-phone/recipes-phone/*/files/*.service")
	if err != nil || len(units) == 0 {
		t.Fatalf("no units: %v", err)
	}
	adjust := regexp.MustCompile(`(?m)^OOMScoreAdjust=(-?\d+)\s*$`)
	out := map[string]int{}
	for _, u := range units {
		raw, err := os.ReadFile(u)
		if err != nil {
			t.Fatal(err)
		}
		if m := adjust.FindAllSubmatch(raw, -1); m != nil {
			out[strings.TrimSuffix(filepath.Base(u), ".service")], _ = strconv.Atoi(string(m[len(m)-1][1]))
		}
	}
	return out
}

func ownOOMScore(score int) error {
	return os.WriteFile("/proc/self/oom_score_adj", []byte(strconv.Itoa(score)), 0)
}

func oomScoreOf(t *testing.T, pid int) int {
	t.Helper()
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/oom_score_adj")
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The Shell's own services take their units' places for the kernel's OOM
// killer, a restarted one too. They kept the score they started with, the
// Shell's before it took -900 (0): chain r112's QEMU OOM, after the frozen
// app, ended phone-mediad (unit -200) on one image and phone-storesrv (unit
// 500) on the other, where the phone would end neither before the other.
func TestServicesTakeTheirUnitsOOMScores(t *testing.T) {
	units := unitOOMScores(t)
	// Above every place, so that each shows: a service left at the score
	// it inherited passes where its place is the same.
	own := oomScoreOf(t, os.Getpid())
	from := max(own, 600)
	if err := ownOOMScore(from); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ownOOMScore(own) })
	// Below the lowest score a process was given only root may go; the
	// services start with this process's.
	mayGo := func(score int) bool {
		if ownOOMScore(score) != nil {
			return false
		}
		if err := ownOOMScore(from); err != nil {
			t.Fatal(err)
		}
		return true
	}
	// A stand-in for each unit with a place serves the sockets of the run
	// directory it is given, or the address file of a cloud server's.
	var socks []string
	for _, s := range []string{svc.MediadSock, svc.MediadFramesSock, svc.KeystoredSock, svc.TelephonydSock, svc.AudiodSock,
		svc.ImedSock, svc.NfcdSock, svc.SmsdSock, svc.DisplaydSock, svc.PushdSock} {
		socks = append(socks, `"$2/`+s+`"`)
	}
	stand := "while [ $# -gt 0 ]; do\n  case \"$1\" in\n  --run-dir) touch " + strings.Join(socks, " ") +
		" ;;\n  --addr-file) echo http://127.0.0.1:40126 > \"$2\" ;;\n  esac\n  shift\ndone\nexec sleep 60\n"
	scripts := map[string]string{}
	for name := range units {
		scripts[name] = stand
	}
	bin, run, state := fakeServices(t, scripts)
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	check := func(name string, cmd *exec.Cmd) {
		t.Helper()
		unit := filepath.Base(cmd.Path)
		want, ok := units[unit]
		got := oomScoreOf(t, cmd.Process.Pid)
		switch {
		case !ok:
			t.Errorf("%s: meta-phone's %s.service has no OOMScoreAdjust", name, unit)
		case got == want:
		case got == from && !mayGo(want):
			t.Logf("%s: oom_score_adj %d: only root may lower it to %d", name, got, want)
		default:
			t.Errorf("%s: oom_score_adj %d, want its unit's %d", name, got, want)
		}
	}
	s.mu.Lock()
	procs := maps.Clone(s.procs)
	s.mu.Unlock()
	var line []string
	started := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(procs)) {
		check(name, procs[name])
		line = append(line, name+" "+strconv.Itoa(oomScoreOf(t, procs[name].Process.Pid)))
		started[filepath.Base(procs[name].Path)] = true
	}
	for unit := range serviceOOMScores {
		if !started[unit] {
			t.Errorf("%s did not start", unit)
		}
	}
	if got, want := s.oomScores(), strings.Join(line, ", "); got != want {
		t.Errorf("the selftest's line %q, want %q", got, want)
	}
	old := procs["phone-storesrv"]
	if err := s.kill("phone-storesrv"); err != nil {
		t.Fatal(err)
	}
	next := old
	for end := time.Now().Add(5 * time.Second); next == old && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		next = s.procs["phone-storesrv"]
		s.mu.Unlock()
	}
	if next == old {
		t.Fatal("phone-storesrv was not started again")
	}
	check("phone-storesrv started again", next)
}

// serviceOOMScores is the units' OOMScoreAdjust (scripts/yocto-check.py
// holds those to docs/17 §5.6), the lower ones too, which only root sets.
func TestServiceOOMScoresAreTheUnits(t *testing.T) {
	units := unitOOMScores(t)
	for name, score := range serviceOOMScores {
		if want, ok := units[name]; !ok {
			t.Errorf("%s: no unit with an OOMScoreAdjust in meta-phone", name)
		} else if score != want {
			t.Errorf("%s: %d, its unit's OOMScoreAdjust %d", name, score, want)
		}
	}
}

// A non-zero exit is a crash, before the socket appears or after; so is a
// zero exit once the service has served.
func TestACrashedServiceIsRestarted(t *testing.T) {
	once := func(name, sock, first string) string {
		return "echo run >> \"$2/" + name + ".runs\"\n" +
			"if [ \"$(wc -l < \"$2/" + name + ".runs\")\" -eq 1 ]; then " + first + "; fi\n" +
			"touch \"$2/" + sock + "\"\nexec sleep 60\n"
	}
	bin, run, state := fakeServices(t, map[string]string{
		"phone-smsd": once("phone-smsd", svc.SmsdSock, "exit 1"),
		"phone-nfcd": once("phone-nfcd", svc.NfcdSock, "touch \"$2/"+svc.NfcdSock+"\"; exit 0"),
	})
	s, err := startServices(bin, run, state, "", []string{"--sink", "auto"}, false, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && runs(t, run, "phone-nfcd") < 2 {
		time.Sleep(50 * time.Millisecond)
	}
	for _, name := range []string{"phone-smsd", "phone-nfcd"} {
		if n := runs(t, run, name); n != 2 || s.hasDeclined(name) {
			t.Errorf("%s ran %d times, declined %v", name, n, s.hasDeclined(name))
		}
	}
}

type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// supervised supervises one service, phone-x, as startServices does, with
// the restart pause and the crash-loop window given; the log is kept.
func supervised(t *testing.T, pause, window time.Duration, start func() (*exec.Cmd, error)) (*services, *logBuffer) {
	t.Helper()
	oldPause, oldWindow, oldOut, oldFlags := restartPause, crashLoopWindow, log.Writer(), log.Flags()
	restartPause, crashLoopWindow = pause, window
	logs := &logBuffer{}
	log.SetOutput(logs)
	log.SetFlags(0)
	s := &services{procs: map[string]*exec.Cmd{}, declined: map[string]bool{}, exited: map[string]*os.ProcessState{}, starts: map[string]int{}}
	t.Cleanup(func() {
		s.stop()
		restartPause, crashLoopWindow = oldPause, oldWindow
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
	})
	cmd, err := start()
	if err != nil {
		t.Fatal(err)
	}
	s.procs["phone-x"], s.starts["phone-x"] = cmd, 1
	s.supervise("phone-x", "", start, cmd)
	return s, logs
}

func endsAtOnce() (*exec.Cmd, error) {
	cmd := exec.Command("sh", "-c", "exit 3")
	return cmd, cmd.Start()
}

func startsOf(s *services) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts["phone-x"]
}

// A service that ends now and then (here: every restart pause, never 21
// times within the crash-loop window) is always started again; before, the
// supervisor stopped after 20 restarts in phone-shell's life.
func TestAServiceThatEndsNowAndThenIsAlwaysRestarted(t *testing.T) {
	s, logs := supervised(t, 5*time.Millisecond, 20*time.Millisecond, endsAtOnce)
	want := crashLoopRestarts + 10
	for end := time.Now().Add(10 * time.Second); startsOf(s) < want && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if n := startsOf(s); n < want {
		t.Fatalf("started %d times, want at least %d; log:\n%s", n, want, logs)
	}
	if strings.Contains(logs.String(), "not restarted again") {
		t.Errorf("given up:\n%s", logs)
	}
}

// A crash loop is given up, and the log says so once: how often it ended,
// within how long, and how it ended the last time.
func TestACrashLoopIsGivenUpWithAWord(t *testing.T) {
	s, logs := supervised(t, time.Millisecond, time.Minute, endsAtOnce)
	for end := time.Now().Add(10 * time.Second); !strings.Contains(logs.String(), "not restarted again") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	out := logs.String()
	if n := strings.Count(out, "not restarted again"); n != 1 {
		t.Fatalf("said %d times that it gave up; log:\n%s", n, out)
	}
	if !regexp.MustCompile(`phone-x ended 21 times within \S+, the last time exit status 3; not restarted again`).MatchString(out) {
		t.Errorf("the line does not say how often and how it ended:\n%s", out)
	}
	if n := startsOf(s); n != crashLoopRestarts+1 || s.running("phone-x") {
		t.Errorf("started %d times, running %v; want %d and given up", n, s.running("phone-x"), crashLoopRestarts+1)
	}
}

// A service whose next process cannot be started stays down, and the log
// says so.
func TestAServiceThatCannotStartAgainSaysSo(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "phone-x")
	n := 0
	start := func() (*exec.Cmd, error) {
		if n++; n == 1 {
			return endsAtOnce()
		}
		cmd := exec.Command(gone)
		return cmd, cmd.Start()
	}
	s, logs := supervised(t, time.Millisecond, time.Minute, start)
	for end := time.Now().Add(10 * time.Second); !strings.Contains(logs.String(), "phone-x: ") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if out := logs.String(); !regexp.MustCompile(`phone-x: cannot start it again: .*; it stays down`).MatchString(out) {
		t.Errorf("the log does not say it stays down:\n%s", out)
	}
	if s.running("phone-x") {
		t.Error("phone-x runs")
	}
}
