// phone-shell runs the system shell in a terminal (development, SSH, serial
// console) or headless for automated verification.
//
//	phone-shell                 interactive; uses /run/phone services if present,
//	                            otherwise starts private ones under ~/.local/state/phone-sim
//	phone-shell --selftest      run the built-in end-to-end scenario and exit 0/1
//	phone-shell --script f.txt  run a custom key script headless
package shellcmd

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/adler32"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	cv "github.com/kario-os/kario/canvas"
	"github.com/kario-os/kario/factory"
	"github.com/kario-os/kario/ime"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/shell"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// rebootEnv tells a phone-shell started over in place that the phone
// restarted: its services start again (after a factory reset's wipe).
const rebootEnv = "PHONE_REBOOTED"

// services are the private instances phone-shell starts itself. Like
// systemd on the device, it restarts one that exits; one that exits with
// status 0 before its socket appears has declined (nothing to serve on this
// board: phone-nfcd without an NFC controller) and stays down.
type services struct {
	mu       sync.Mutex
	procs    map[string]*exec.Cmd
	declined map[string]bool
	// exited is how a service's last process ended, while no other runs;
	// starts counts its processes.
	exited   map[string]*os.ProcessState
	starts   map[string]int
	stopping bool
	wg       sync.WaitGroup
}

// A service that ends is started again restartPause later. One started again
// crashLoopRestarts times within crashLoopWindow is in a crash loop and is
// given up; one that ends now and then is always started again.
var (
	restartPause    = time.Second
	crashLoopWindow = 2 * time.Minute
)

const crashLoopRestarts = 20

func (s *services) supervise(name, sock string, start func() (*exec.Cmd, error), cmd *exec.Cmd) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var ends []time.Time
		for {
			err := cmd.Wait()
			_, serr := os.Stat(sock)
			now := time.Now()
			if ends = append(ends, now); len(ends) > crashLoopRestarts+1 {
				ends = ends[1:]
			}
			looping := len(ends) > crashLoopRestarts && now.Sub(ends[0]) < crashLoopWindow
			s.mu.Lock()
			stopping := s.stopping
			done := stopping || looping
			// Declined together with the exit: startServices reads the
			// exit first and then whether the service declined.
			declined := !done && err == nil && sock != "" && serr != nil
			s.exited[name] = cmd.ProcessState
			s.declined[name] = s.declined[name] || declined
			s.mu.Unlock()
			if done {
				if !stopping {
					log.Printf("%s ended %d times within %s, the last time %v; not restarted again",
						name, len(ends), now.Sub(ends[0]).Round(time.Millisecond), cmd.ProcessState)
				}
				return
			}
			if declined {
				log.Printf("%s exited before serving: nothing for it on this board; not restarted", name)
				return
			}
			log.Printf("%s exited (%v); restarting", name, err)
			time.Sleep(restartPause)
			next, err := start()
			if err != nil {
				log.Printf("%s: cannot start it again: %v; it stays down", name, err)
				return
			}
			s.mu.Lock()
			// stop came in the pause and waits for this supervisor.
			if s.stopping {
				_ = next.Process.Kill()
			}
			s.procs[name] = next
			s.starts[name]++
			delete(s.exited, name)
			s.mu.Unlock()
			cmd = next
		}
	}()
}

// running reports whether a process of the service runs (or has ended
// but not been reaped yet).
func (s *services) running(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited[name] == nil
}

// describe says whether the service's process runs, and in words whether
// it runs or how the last one ended, and how many were started; both from
// one look, so a restart cannot come between them.
func (s *services) describe(name string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	starts := ""
	if n := s.starts[name]; n > 1 {
		starts = fmt.Sprintf(", started %d times", n)
	}
	if st := s.exited[name]; st != nil {
		return false, fmt.Sprintf("it exited (%s%s)", st, starts)
	}
	pid := 0
	if p := s.procs[name]; p != nil && p.Process != nil {
		pid = p.Process.Pid
	}
	return true, fmt.Sprintf("it is still running (pid %d%s)", pid, starts)
}

// oomScores says each running service's oom_score_adj, by name.
func (s *services) oomScores() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, name := range slices.Sorted(maps.Keys(s.procs)) {
		p := s.procs[name]
		if p.Process == nil || s.exited[name] != nil {
			continue
		}
		score := "?"
		if raw, err := os.ReadFile("/proc/" + strconv.Itoa(p.Process.Pid) + "/oom_score_adj"); err == nil {
			score = strings.TrimSpace(string(raw))
		}
		out = append(out, name+" "+score)
	}
	return strings.Join(out, ", ")
}

func (s *services) hasDeclined(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.declined[name]
}

// kill ends one service abruptly (the supervisor starts it again).
func (s *services) kill(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.procs[name]
	if p == nil || p.Process == nil {
		return fmt.Errorf("no service %s", name)
	}
	return p.Process.Kill()
}

func (s *services) stop() {
	s.mu.Lock()
	s.stopping = true
	for _, p := range s.procs {
		if p.Process != nil {
			_ = p.Process.Kill()
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// dumpLogs prints the end of the shell, service and app logs after a failed
// selftest: on the device the run directory is gone once the image powers off.
func dumpLogs(runDir string) {
	paths, _ := filepath.Glob(filepath.Join(runDir, "*.log"))
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		n := 12
		if filepath.Base(p) == "shell.log" {
			n = 60
		}
		lines := lastLines(raw, n)
		fmt.Printf("--- %s (last %d lines)\n", filepath.Base(p), len(lines))
		for _, l := range lines {
			fmt.Println("  " + l)
		}
	}
}

// logsEnv names a directory the logs of a failed selftest are copied into
// (keepLogs): the image hands them to the host as console files
// (selftest-boot.sh), the run directory being gone once phone-shell ends.
const logsEnv = "PHONE_SELFTEST_LOGS"

// keepShellLog, keepLog, keepLogsMax: the most kept of the Shell's log, of
// another one, and of them all, in bytes (the end of each, whole lines): the
// emulator's console carries a few kilobytes a second.
const (
	keepShellLog = 64 << 10
	keepLog      = 16 << 10
	keepLogsMax  = 192 << 10
)

// keepLogs copies the end of each of the run directory's logs into dir: the
// Shell's first, then the others the latest written first, until keepLogsMax.
func keepLogs(runDir, dir string) error {
	paths, _ := filepath.Glob(filepath.Join(runDir, "*.log"))
	type logFile struct {
		path string
		mod  time.Time
	}
	var logs []logFile
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			logs = append(logs, logFile{p, st.ModTime()})
		}
	}
	slices.SortStableFunc(logs, func(a, b logFile) int {
		if sa, sb := filepath.Base(a.path) == "shell.log", filepath.Base(b.path) == "shell.log"; sa != sb {
			if sa {
				return -1
			}
			return 1
		}
		return b.mod.Compare(a.mod)
	})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	left := keepLogsMax
	for _, l := range logs {
		most := keepLog
		if filepath.Base(l.path) == "shell.log" {
			most = keepShellLog
		}
		raw, err := tailBytes(l.path, min(most, left))
		if err != nil || len(raw) == 0 {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(l.path)), raw, 0o644); err != nil {
			return err
		}
		if left -= len(raw); left <= 0 {
			break
		}
	}
	return nil
}

// tailBytes is the end of the file, at most n bytes, from the start of a line.
func tailBytes(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	at := max(0, st.Size()-int64(n))
	raw := make([]byte, st.Size()-at)
	if _, err := io.ReadFull(io.NewSectionReader(f, at, int64(len(raw))), raw); err != nil {
		return nil, err
	}
	if at > 0 {
		_, raw, _ = bytes.Cut(raw, []byte("\n"))
	}
	return raw, nil
}

func lastLines(raw []byte, n int) []string {
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	return lines[max(0, len(lines)-n):]
}

// logTail is the end of what a service wrote to its log from the offset
// from on (the run directory's logs outlive a session): at most n lines,
// read from the last 16 KiB.
func logTail(path string, from int64, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= from {
		return nil
	}
	at := max(from, st.Size()-16<<10)
	raw := make([]byte, st.Size()-at)
	if _, err := f.ReadAt(raw, at); err != nil {
		return nil
	}
	if at > from {
		_, raw, _ = bytes.Cut(raw, []byte("\n"))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return lastLines(raw, n)
}

// stopChildren kills what an earlier image of this process started and
// nothing supervises any more: the services, once an in-place restart has
// handed the Shell over.
func stopChildren() {
	me := strconv.Itoa(os.Getpid())
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, st := range stats {
		raw, err := os.ReadFile(st)
		if err != nil {
			continue
		}
		f := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:]))
		if len(f) < 2 || f[1] != me {
			continue
		}
		pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(st)))
		_ = syscall.Kill(pid, syscall.SIGKILL)
		var ws syscall.WaitStatus
		_, _ = syscall.Wait4(pid, &ws, 0, nil)
	}
}

// ctsApps installs the compatibility probe for a --cts run.
func ctsApps(cts, prefix string) []string {
	if cts == "" {
		return nil
	}
	return []string{filepath.Join(prefix, "share", "phone", "cts")}
}

// appsDirs are the directories of app manifests loaded beside the
// system's: the compatibility probe's for --cts, then each --extra-apps.
func appsDirs(cts, prefix string, extra []string) []string {
	return append(ctsApps(cts, prefix), extra...)
}

// withExtra is the scenario with a product's own parts (--extra) after it,
// refused unless shell.ExtraParts takes them.
func withExtra(script, path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err := shell.ExtraParts(script, string(b)); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return script + "\n" + string(b), nil
}

// appNets: the apps are in network namespaces of their own; a test's
// stand-in.
var appNets = svc.AppNets

// appEnv tells apps where the simulated app servers are: the private ones
// started here, or what the system services' environment says; and in a
// selftest that compares snapshots, the seed of what they draw at random.
// The messaging app's server is only ever the product's: no private one
// stands in for it. The merchant server is the private chat server, the
// demo merchant, where it runs. With the apps in network namespaces of
// their own (appNets) a server on the phone's loopback is at the service
// address (svc.AppURL), where the stand-ins listen then.
func appEnv(runDir string, scale int, compare bool) []string {
	env := []string{"PHONE_TIMEOUT_SCALE=" + strconv.Itoa(max(1, scale))}
	forApps := func(url string) string { return url }
	if appNets() {
		forApps = svc.AppURL
	}
	for v, file := range map[string]string{ui.EnvChatServer: svc.ChatsrvAddr, ui.EnvStoreServer: svc.StoresrvAddr, ui.EnvPayServer: svc.PaysrvAddr,
		ui.EnvMerchantServer: svc.ChatsrvAddr} {
		url := os.Getenv(v)
		if raw, err := os.ReadFile(filepath.Join(runDir, file)); err == nil {
			url = strings.TrimSpace(string(raw))
		}
		if url != "" {
			env = append(env, v+"="+forApps(url))
		}
	}
	if url := os.Getenv(ui.EnvMessagingServer); url != "" {
		env = append(env, ui.EnvMessagingServer+"="+forApps(url))
	}
	if compare {
		env = append(env, ui.EnvTestSeed+"="+strconv.Itoa(ui.TestSeed))
	}
	// A coverage build's apps write their counters where the Shell's go
	// (make coverage).
	if d := os.Getenv("GOCOVERDIR"); d != "" {
		env = append(env, "GOCOVERDIR="+d)
	}
	return env
}

// mediadArgs: in a selftest that compares snapshots every photo of the
// synthetic camera is the same; a scaled run's mediad gives its decoders
// as much longer to read a video.
func mediadArgs(runDir string, compare bool, scale int) []string {
	args := []string{"--run-dir", runDir, "--test-codes"}
	if compare {
		args = append(args, "--test-stills")
	}
	if scale > 1 {
		args = append(args, "--timeout-scale", strconv.Itoa(scale))
	}
	return args
}

// privateModem is the backend of the Shell's own telephonyd: the image's
// SKU's when the Shell runs a phone with its own services (in a chroot on
// another system, 24-sku-framework.md §6.2); the simulated baseband for
// scripts, which call the simulated network, and on the developer machine.
func privateModem(sku shell.SKU, headless bool) string {
	if headless || sku.ID == "" {
		return ""
	}
	return sku.Modem
}

// privateAudio is how the Shell's own audiod plays and sets the card up:
// the image's SKU's sound card (sku.json's audio, the board's values the
// device's phone-audiod has from its unit) where it names one: the PCM for
// media (a board whose UCM profile routes it elsewhere than card 0's first
// PCM, the 6T's speaker), its UCM set-up for media, and for calls only with
// the SKU's own modem, which carries a call's sound (a script's calls are
// the simulated baseband's, whose far end audiod plays itself); else what
// audiod finds.
func privateAudio(sku shell.SKU, headless bool) []string {
	args := privateSink(sku, headless)
	if headless {
		// The selftest's stand-ins for headsets, USB and Bluetooth
		// devices, its recordings of a set length and its stuck or
		// failing speech engine.
		args = append(args, "--sim-outputs", "--sim-mic", "--sim-speech")
	}
	return args
}

func privateSink(sku shell.SKU, headless bool) []string {
	a := sku.Audio
	if sku.ID == "" || a.PCM == "" {
		return []string{"--sink", "auto"}
	}
	args := []string{"--sink", "alsa:" + a.PCM}
	if a.Card == "" || a.Verb == "" {
		return args
	}
	args = append(args, "--ucm-card", a.Card, "--ucm-verb", a.Verb)
	if a.Device != "" {
		args = append(args, "--ucm-device", a.Device)
	}
	if privateModem(sku, headless) == "" || a.CallVerb == "" || a.Earpiece == "" {
		return args
	}
	for _, f := range [][2]string{{"--ucm-call-verb", a.CallVerb}, {"--ucm-earpiece", a.Earpiece}, {"--ucm-earpiece-pcm", a.EarpiecePCM},
		{"--ucm-speaker", a.CallSpeaker}, {"--ucm-speaker-pcm", a.CallSpeakerPCM}, {"--ucm-mic", a.CallMic}} {
		if f[1] != "" {
			args = append(args, f[0], f[1])
		}
	}
	return args
}

func telephonydArgs(runDir, stateDir, modem string) []string {
	args := []string{"--run-dir", runDir, "--state-dir", stateDir}
	if modem != "" {
		args = append(args, "--modem", modem)
	}
	return args
}

// socketWait, socketWaitMax: startServices waits for a service's socket
// socketWait from when it starts waiting for it (once the sockets before it
// appeared), and while the service's process runs up to socketWaitMax: on a
// busy machine (the host's make test, every package's tests at once) a Go
// service's cold start can take longer than socketWait. Both are times the
// timeout scale.
var socketWait, socketWaitMax = 3 * time.Second, 15 * time.Second

// served: a service's socket is there, or its address file holds the
// address: apps get what appEnv reads there once the services are up, for
// the whole run, and a server that makes the file before it writes the
// address has it there empty in between.
func served(path string) bool {
	if strings.HasSuffix(path, ".addr") {
		raw, err := os.ReadFile(path)
		return err == nil && len(bytes.TrimSpace(raw)) > 0
	}
	_, err := os.Stat(path)
	return err == nil
}

// serviceOOMScores is each service's place for the kernel's OOM killer, by
// its program: its unit's OOMScoreAdjust on the phone (docs/17 §5.6), so an
// OOM in the selftest chooses among them as on the phone. A service starts
// with the Shell's score: at first the one it had before it took its own
// (-900), -900 when started again.
var serviceOOMScores = map[string]int{
	"phone-telephonyd": -900,
	"phone-audiod":     -200, "phone-displayd": -200, "phone-imed": -200, "phone-keystored": -200,
	"phone-mediad": -200, "phone-nfcd": -200, "phone-pushd": -200, "phone-smsd": -200,
	"phone-chatsrv": 500, "phone-pushgw": 500, "phone-storesrv": 500,
}

// setServiceOOMScore gives a service started from bin its place. Below the
// score it inherited only root may go: on the developer machine a system
// service's place stays the Shell's.
func setServiceOOMScore(name, bin string, pid int) {
	score, ok := serviceOOMScores[bin]
	if !ok {
		return
	}
	err := os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte(strconv.Itoa(score)), 0)
	if err != nil && os.Geteuid() == 0 {
		log.Printf("%s: oom_score_adj %d: %v", name, score, err)
	}
}

// startServices starts the Shell's own services and waits for their
// sockets, socketWait each, times scale (--timeout-scale: under emulation
// with other emulators beside it a service can take longer to start). The
// error of one that does not come up says whether it still runs or how it
// ended, and what it wrote to its log.
func startServices(binDir, runDir, stateDir, modem string, audio []string, compare bool, scale int) (*services, error) {
	s := &services{procs: map[string]*exec.Cmd{}, declined: map[string]bool{}, exited: map[string]*os.ProcessState{}, starts: map[string]int{}}
	type wait struct {
		name, sock, log string
		from            int64 // the log's size before this start
	}
	var waits []wait
	// The run directory outlives a session (make run): a previous run's
	// socket or address file would pass for this run's before the service is
	// up, and apps would get the old server's port.
	for _, name := range []string{svc.MediadSock, svc.MediadFramesSock, svc.KeystoredSock, svc.TelephonydSock, svc.AudiodSock,
		svc.ImedSock, svc.PushdSock, svc.ChatsrvAddr, svc.StoresrvAddr, svc.PaysrvAddr, svc.PushgwAddr, svc.PushgwBAddr, svc.NfcdSock, svc.SmsdSock, svc.DisplaydSock} {
		_ = os.Remove(filepath.Join(runDir, name))
	}
	// The simulated gateway is a cluster of two instances: they share a
	// secret and the server identity (made here, as a deployment would
	// install it), and the device and the chat sample's server know both.
	gwTLS := filepath.Join(runDir, "pushgw-tls")
	clusterKey := filepath.Join(runDir, "pushgw-cluster.key")
	if err := pushCluster(gwTLS, clusterKey); err != nil {
		return nil, err
	}
	gwAddrs := filepath.Join(runDir, svc.PushgwAddr) + "," + filepath.Join(runDir, svc.PushgwBAddr)
	gateway := func(name, peer string) []string {
		return []string{"--listen", "127.0.0.1:0", "--addr-file", filepath.Join(runDir, name+".addr"),
			"--state", filepath.Join(runDir, name+"-state.json"), "--trust-root", keystore.RootPubPath(stateDir),
			"--tls-dir", gwTLS, pushTransport(), "--cluster-key", clusterKey, "--peer-addr-file", filepath.Join(runDir, peer+".addr")}
	}
	for _, one := range []struct {
		name     string
		args     []string
		optional bool
		bin      string   // the binary, when not the service's name
		socks    []string // what it serves on, waited for before the Shell starts
	}{
		{"phone-mediad", mediadArgs(runDir, compare, scale), false, "", []string{svc.MediadSock, svc.MediadFramesSock}},
		// Its device is the run's own (a selftest's, the developer
		// machine's), not the one whose bootloader started this machine:
		// no boot state from the command line (keystore.ReadCmdline).
		{"phone-keystored", []string{"--run-dir", runDir, "--state-dir", stateDir, "--cmdline", ""}, false, "", []string{svc.KeystoredSock}},
		{"phone-telephonyd", telephonydArgs(runDir, stateDir, modem), true, "", []string{svc.TelephonydSock}},
		{"phone-audiod", append([]string{"--run-dir", runDir}, audio...), true, "", []string{svc.AudiodSock}},
		{"phone-imed", []string{"--run-dir", runDir, "--state-dir", stateDir}, true, "", []string{svc.ImedSock}},
		{"phone-nfcd", []string{"--run-dir", runDir, "--state-dir", stateDir}, true, "", []string{svc.NfcdSock}},
		{"phone-smsd", []string{"--run-dir", runDir, "--state-dir", stateDir}, true, "", []string{svc.SmsdSock}},
		// The simulated 60/120 Hz panel, also in the emulator's selftest:
		// the phone's own one is systemd's instance (08-display-adaptive-refresh.md).
		{"phone-displayd", []string{"--run-dir", runDir, "--panel", "sim"}, true, "", []string{svc.DisplaydSock}},
		// The simulated cloud gateway runs next to the device here; pushd
		// reads the instances' URLs from the files they write.
		{"phone-pushgw", gateway("pushgw", "pushgw-b"), true, "", nil},
		{"phone-pushgw-b", gateway("pushgw-b", "pushgw"), true, "phone-pushgw", nil},
		{"phone-pushd", []string{"--run-dir", runDir, "--state-dir", stateDir, "--gateway-file", gwAddrs,
			"--gateway-cert", push.CertPath(gwTLS)}, true, "", []string{svc.PushdSock}},
		// The chat sample's server (examples/chat-sample); apps learn its URL from
		// their environment. It is also the demo merchant: its signing key is
		// the server's, beside the run; it registers the key with the pay
		// sample's server, which is that app's data directory, so clearing
		// the app's data or a factory reset makes it register again.
		{"phone-chatsrv", []string{"--listen", "127.0.0.1:0", "--addr-file", filepath.Join(runDir, svc.ChatsrvAddr), "--gateway-file", gwAddrs,
			"--gateway-cert", push.CertPath(gwTLS), "--merchant-dir", filepath.Join(filepath.Dir(runDir), "chatsrv"),
			"--merchant-registry", filepath.Join(stateDir, "apps", "com.example.pay", "merchants.json")}, true, "", []string{svc.ChatsrvAddr}},
		// The store backend; its root goes where the factory provisions the
		// stores a device trusts. It pushes phones to sync through the gateway.
		// It knows buyers by the assertions of the account server the
		// selftest simulates in the Shell, whose root that puts in the run
		// directory.
		{"phone-storesrv", []string{"--listen", "127.0.0.1:0", "--addr-file", filepath.Join(runDir, svc.StoresrvAddr),
			"--data", filepath.Join(filepath.Dir(runDir), "storesrv"), "--root-out", filepath.Join(stateDir, "factory", "stores", "store.pub"),
			"--admin-token-file", filepath.Join(runDir, "storesrv-admin.token"), "--gateway-file", gwAddrs,
			"--gateway-cert", push.CertPath(gwTLS), "--account-roots", filepath.Join(runDir, svc.AccountRoots)}, true, "", []string{svc.StoresrvAddr}},
		// The payment app's server, where that app's package installed it
		// (kario-os/feiqian); its ledger is the server's, out of the reach
		// of the device's factory reset, as the store's data is. A
		// phone-paysrv older than its --gateway-file (feiqian before
		// 2026-12-25) refuses the flag and does not start.
		{"phone-paysrv", []string{"--listen", "127.0.0.1:0", "--addr-file", filepath.Join(runDir, svc.PaysrvAddr),
			"--state", filepath.Join(filepath.Dir(runDir), "paysrv"), "--trust-root", keystore.RootPubPath(stateDir),
			"--gateway-file", gwAddrs, "--gateway-cert", push.CertPath(gwTLS)}, true, "", []string{svc.PaysrvAddr}},
	} {
		bin := one.bin
		if bin == "" {
			bin = one.name
		}
		if _, err := os.Stat(filepath.Join(binDir, bin)); err != nil && one.optional {
			continue
		}
		logPath := filepath.Join(runDir, one.name+".log")
		logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		from, _ := logf.Seek(0, io.SeekEnd)
		sock := ""
		for i, k := range one.socks {
			if i == 0 {
				sock = filepath.Join(runDir, k)
			}
			waits = append(waits, wait{one.name, k, logPath, from})
		}
		start := func() (*exec.Cmd, error) {
			cmd := exec.Command(filepath.Join(binDir, bin), one.args...)
			cmd.Stdout, cmd.Stderr = logf, logf
			cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
			if err := shell.StartProcess(cmd); err != nil {
				return cmd, err
			}
			setServiceOOMScore(one.name, bin, cmd.Process.Pid)
			return cmd, nil
		}
		cmd, err := start()
		if err != nil {
			s.stop()
			return nil, fmt.Errorf("%s: %w", one.name, err)
		}
		s.procs[one.name] = cmd
		s.starts[one.name] = 1
		s.supervise(one.name, sock, start, cmd)
	}
	budget, most := socketWait*time.Duration(max(1, scale)), socketWaitMax*time.Duration(max(1, scale))
	for _, w := range waits {
		p := filepath.Join(runDir, w.sock)
		t0 := time.Now()
		for {
			// Whether it runs first: a service that declined has
			// exited by then. The message says what this look saw.
			alive, how := s.describe(w.name)
			if served(p) || s.hasDeclined(w.name) {
				break
			}
			if waited := time.Since(t0); waited > most || waited > budget && !alive {
				msg := fmt.Sprintf("%s: its socket %s did not appear in %v: %s", w.name, p, waited.Round(100*time.Millisecond), how)
				s.stop()
				if tail := logTail(w.log, w.from, 12); tail != nil {
					msg += "; the end of its log " + w.log + ":\n  " + strings.Join(tail, "\n  ")
				} else {
					msg += "; it wrote nothing to its log " + w.log
				}
				return nil, errors.New(msg)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	return s, nil
}

// self is the path this program was started by, to start it again: on a
// device the link to kario-system named for the Shell, which names the
// process; else the executable.
func self() string {
	if strings.Contains(os.Args[0], "/") {
		if p, err := filepath.Abs(os.Args[0]); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath(os.Args[0]); err == nil {
		return p
	}
	exe, _ := os.Executable()
	return exe
}

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	if shell.KeepServerApart() || shell.SandboxNetProbe() {
		return
	}
	shell.ServeProcesses(shellMain)
}

func shellMain() {
	_ = shell.DisableHugePages()
	exe, _ := os.Executable()
	run := self()
	// The prctl only covers memory touched from now on: start over once with
	// the runtime's own switch so its first heap arenas skip huge pages too
	// (children inherit both).
	if g := os.Getenv("GODEBUG"); !strings.Contains(g, "disablethp=1") && run != "" {
		_ = os.Setenv("GODEBUG", strings.TrimPrefix(g+",disablethp=1", ","))
		_ = syscall.Exec(run, os.Args, os.Environ())
	}
	// Apps a previous Shell left running (systemd's fd store, or an in-place
	// restart).
	inherited := shell.InheritedApps()
	resumeFile, resumeBase := os.Getenv("PHONE_RESUME"), os.Getenv("PHONE_RESUME_BASE")
	// rebooted: the previous process restarted the phone (a factory reset):
	// its services are gone, and the new boot starts them again.
	rebooted := os.Getenv(rebootEnv) == "1"
	os.Unsetenv("PHONE_RESUME")
	os.Unsetenv("PHONE_RESUME_BASE")
	os.Unsetenv(rebootEnv)
	defPrefix := filepath.Dir(filepath.Dir(exe))
	size := flag.String("size", "40x24", "device screen in cells (WxH)")
	prefix := flag.String("prefix", defPrefix, "install prefix containing bin/, lib/phone/bin, share/phone/apps")
	mode := flag.String("services", "auto", "auto | system (/run/phone) | spawn (private instances)")
	simDir := flag.String("sim-dir", filepath.Join(os.Getenv("HOME"), ".local", "state", "phone-sim"), "base dir for private services")
	selftest := flag.Bool("selftest", false, "run the built-in end-to-end scenario headless")
	ctsPath := flag.String("cts", "", "compatibility run: the selftest, then a JSON report (cases, capabilities exercised) written here")
	script := flag.String("script", "", "run a key script headless")
	resumeAt := flag.String("resume-file", "", "with --script: where shell-crash leaves the script's state; a run that finds it continues from there")
	snapDir := flag.String("snap-dir", "", "write snapshots from snap steps here")
	baselines := flag.String("baselines", "", "with --selftest or --script: compare the snapshots (--snap-dir's text, --pixel-dir's pixels) with the baselines in this directory, a difference failing its case (shell/testdata/snapshots)")
	updateBaselines := flag.Bool("update-baselines", false, "with --baselines: record this run's snapshots as the baselines instead; with --parts those parts' only, the other baselines left as they are; with --parallel each part into a copy of its own, put together at the end")
	baselineImages := flag.String("baseline-images", "", "with --baselines and --pixel-dir: keep the pixel baselines' PNGs here (not in git), to draw a difference")
	uncomparedOK := flag.Bool("uncompared-ok", false, "with --baselines: pass a run that compares none of its pixel (or text) snapshots, there being no baselines for its renderer, form factor and fonts or every one skipped, which otherwise fails: a machine that only wants the screens drawn (make pixel-selftest PIXEL_NO_BASELINES=1)")
	scale := flag.Int("timeout-scale", 1, "multiply selftest timeouts (slow emulation)")
	keypad := flag.String("keypad", "", "device keypad: qwerty (full keyboard) or t9 (9-key; digits type); default from --device")
	device := flag.String("device", "", "form factor: "+deviceIDs()+" (default: the image's SKU, else bar-qwerty)")
	gui := flag.String("gui", "", `pixel renderer to drive ("auto": the image's renderer slot, <prefix>/lib/phone/renderer); with --selftest it runs headless and writes PNGs to --pixel-dir`)
	only := flag.String("only", "", "with --selftest or --script: run only the cases whose name matches this regular expression")
	parts := flag.String("parts", "", `with --selftest or --cts: run only these parts of the scenario (comma-separated names of its "#part" lines), after the boot, each case at its line; the report is then of these parts`)
	extra := flag.String("extra", "", `with --selftest or --cts: a product's own parts of the scenario, a script of "#part" lines whose every case begins with require-app (shell.ExtraParts), after the built-in ones (make yocto-selftest SELFTEST_EXTRA, which the emulator's boot hands over)`)
	parallel := flag.Bool("parallel", false, `with --selftest or --cts: run every part of the scenario at once, each in a phone-shell of its own from the boot (as go test ./shell and the emulators do); their output, snapshots and JUnit report are put together, --cts writes a report a part beside its path (<name>-<part>.json)`)
	keepGoing := flag.Bool("keep-going", false, "with --selftest, --cts or --script: after a failed case start the phone over (the Shell, its services and apps, as a restart of the phone does) and go on with the next case; the run still fails, listing every failure")
	junit := flag.String("junit", "", "with --selftest or --script: write the cases as a JUnit XML report here")
	preview := flag.String("preview", "", `with --gui: serve the screen and take keys on a local web page at this address (e.g. 127.0.0.1:8790), the renderer headless`)
	healthFile := flag.String("health-file", "", "with --gui: written once the renderer and an app, in factory mode the factory screen, are up (the system update health check waits for it)")
	stayOn := flag.Bool("stay-on", false, "bring-up: the screen never times out and the Shell never turns it off (the backlight and the panel stay on, the phone does not sleep); not kept as a setting")
	noHaptics := flag.Bool("no-haptics", false, "bring-up: the vibration motor is left alone; not kept as a setting")
	guiFallback := flag.String("gui-fallback", "auto", `renderer to switch to when the renderer keeps crashing ("auto": <prefix>/lib/phone/renderer-fallback when installed; "" for none)`)
	pixelDir := flag.String("pixel-dir", "", "where the pixel renderer writes snapshots")
	skin := flag.Bool("skin", false, "with --pixel-dir: the renderer also writes each snapshot inside a phone body with its keypad (<name>.skin.png; phone-paint)")
	printPNG := flag.String("print-png", "", "after the selftest, print these pixel snapshots (comma-separated names) on stdout, each a console file in base64 (yocto/qemu-console.py)")
	dump := flag.Bool("dump", false, "print the running shell's state (apps, processes, queues, settings) and exit")
	serviceGoroutines := flag.String("service-goroutines", "", `print a line "pid goroutines" for each Go service serving in this run directory, and exit (the soak run's sampler; a socket systemd holds would start its service)`)
	serviceCall := flag.String("service-call", "", `make one call on the service at this socket, its method and its parameters (JSON) after the flags, print the answer and exit, 1 when it is refused or the socket does not open (the emulator's servicepaths test, as another user): phone-shell --service-call /run/phone/keystored.sock attest '{"app":"phone.pushd","nonce":"n"}'`)
	dumpProfile := flag.Bool("dump-profile", false, "print the product profile merged from the composition layers, and which layer set each key; exit")
	devApp := flag.String("dev-app", "", "the developer's app: a directory kario build wrote, loaded after the system's apps (in place of one with its id) and opened at start (kario run)")
	devRunner := flag.String("dev-runner", "", `with --dev-app, on the developer machine: the program that runs it, outside the sandbox, as a JSON array (["node", "run.mjs"]; the app's module is added)`)
	skuFile := flag.String("sku", "", "the hardware variant to simulate, a sku.json (kario run -sku), in place of the image's share/phone/sku.json")
	profile := flag.String("profile", "", "with --dev-app: write the developer's app's timeline (CPU, memory, pages, capability calls, input to update, ANR pings) here as Chrome Trace Event JSON, for Perfetto (kario run -profile)")
	devKeys := flag.String("dev-keys", "", "where the image's SSH servers read the keys of the computers allowed to log in to the developer account (default: the state directory's devkeys; the emulator's selftest boot names the image's, /var/lib/phone/devkeys)")
	pagesFile := flag.String("render-pages", "", "with --dev-app, --gui and --pixel-dir: snap each page of this JSON array of {name, screen} as the developer's app's, without starting it, to <name>.png (kario preview)")
	crypt := flag.String("crypt", "", "with --selftest, --cts or --script on the Shell's own services, on the image of a board whose data is encrypted: that board's crypt (iv_ino_lblk_64, iv_ino_lblk_32); the run's state directory is encrypted as the phone's: phone-datakeys starts each of its boots, after a restart in place has taken the keys out of the kernel as a power-off does (the directory, in TMPDIR, must be on a file system that takes encryption)")
	var extraApps []string
	flag.Func("extra-apps", "a directory of app manifests (<dir>/<app>/manifest.json) loaded beside the system's, repeatable (the device's switching run: the sample sites, share/phone/examples/websites)", func(s string) error {
		extraApps = append(extraApps, s)
		return nil
	})
	var extraEnv []string
	flag.Func("app-env", "a variable every app gets, KEY=VALUE, repeatable (the store's runtime review names the device and, without a network namespace, its recording proxy)", func(s string) error {
		if k, _, ok := strings.Cut(s, "="); !ok || k == "" {
			return errors.New("KEY=VALUE")
		}
		extraEnv = append(extraEnv, s)
		return nil
	})
	flag.Parse()
	if *dump {
		os.Exit(dumpRunning("/run/phone"))
	}
	if *serviceGoroutines != "" {
		printServiceGoroutines(*serviceGoroutines, os.Stdout)
		return
	}
	if *serviceCall != "" {
		os.Exit(callService(*serviceCall, flag.Args(), os.Stdout))
	}
	if *dumpProfile {
		cfg := shell.Config{AppsDir: filepath.Join(*prefix, "share", "phone", "apps"), StateDir: "/var/lib/phone"}
		p, err := shell.LoadProfile(shell.ProfileDirs(cfg, false)...)
		if err != nil {
			fail(err.Error())
		}
		fmt.Print(p.Dump())
		fmt.Printf("(developer mode adds %s)\n", shell.ProfileDirs(cfg, true)[1])
		return
	}
	guiAuto := *gui == "auto"
	if guiAuto {
		*gui = filepath.Join(*prefix, shell.DefaultRenderer)
	}
	if *guiFallback == "auto" {
		*guiFallback = filepath.Join(*prefix, shell.DefaultRenderer+"-fallback")
	}
	if *ctsPath != "" {
		*selftest = true
	}
	if *extra != "" && (!*selftest || *script != "") {
		fail("--extra goes with --selftest or --cts, not --script")
	}
	sku, err := shell.LoadSKU(filepath.Join(*prefix, "share", "phone"))
	if *skuFile != "" {
		sku, err = shell.SimulatedSKU(*skuFile)
	}
	if err != nil {
		fail(err.Error())
	}
	dev, ok := sku.SKUDevice()
	if *device != "" || !ok {
		if dev, ok = shell.DeviceByID(firstOf(*device, "bar-qwerty")); !ok {
			fail("unknown --device " + *device + "; one of " + deviceIDs())
		}
		// Whatever form it draws, the phone's own keys, touchscreen, sound
		// switch, lid and GPU are the same.
		dev.Keymap, _ = sku.Remap()
		dev.Touch, dev.SoundSwitch, dev.Lid = sku.Touch, sku.SoundSwitch, sku.Lid
		dev = sku.GPU(dev)
	}
	if *keypad == "" {
		*keypad = dev.Keypad
		// Scripts are written for the full keyboard and switch keypads
		// themselves where a case needs the 9-key pad.
		if *keypad == "full" || *selftest || *script != "" {
			*keypad = "qwerty"
		}
	}

	var W, H int
	if _, err := fmt.Sscanf(*size, "%dx%d", &W, &H); err != nil || W < shell.MinTextW || H < shell.MinTextH {
		fail(fmt.Sprintf("--size must be at least %dx%d", shell.MinTextW, shell.MinTextH))
	}
	headless := *selftest || *script != "" || *pagesFile != ""
	compare := headless && *baselines != ""
	runDir, stateDir, persistDir := "/run/phone", "/var/lib/phone", "/var/lib/slots"
	_, sysErr := os.Stat(filepath.Join(runDir, svc.MediadSock))
	useSystem := *mode == "system" || (*mode == "auto" && sysErr == nil && !headless)
	if *crypt != "" && (useSystem || !headless) {
		fail("--crypt goes with --selftest, --cts or --script on the Shell's own services")
	}
	// Factory mode (docs/31-lock-and-biometrics.md §13): asked for on the
	// kernel command line, let in by phone-factory-gate.service's mark, and
	// the keystore still unprovisioned when the Shell asks it itself. Its
	// state is in /run, so nothing of it outlives the boot.
	var factoryUnit *factory.Unit
	if useSystem && factory.RequestedNow() && factory.Active(factory.MarkPath) {
		if _, err := factory.System().Gate(); err != nil {
			fmt.Fprintln(os.Stderr, "phone-shell: no factory mode:", err)
		} else {
			stateDir = filepath.Join(filepath.Dir(factory.MarkPath), "state")
			if err := os.MkdirAll(stateDir, 0o700); err != nil {
				fail(err.Error())
			}
			factoryUnit = factory.Dial("unix:" + filepath.Join(runDir, factory.Sock))
		}
	}
	var runner []string
	if *devRunner != "" {
		if useSystem || *devApp == "" {
			fail("--dev-runner goes with --dev-app, in the developer machine's Shell (not with the device's services)")
		}
		if err := json.Unmarshal([]byte(*devRunner), &runner); err != nil || len(runner) == 0 {
			fail(`--dev-runner: a JSON array of the program and its arguments, e.g. ["node", "run.mjs"]`)
		}
	}
	if *devApp != "" {
		abs, err := filepath.Abs(*devApp)
		if err != nil {
			fail(err.Error())
		}
		*devApp = abs
	}
	if guiAuto && useSystem {
		shell.MoveRenderer(time.Now(), log.New(os.Stdout, "phone-shell: ", 0).Printf, stateDir)
		if p := shell.RendererOverride(stateDir); p != "" {
			// The image's own renderer stays the fallback.
			*guiFallback, *gui = *gui, p
			fmt.Println("phone-shell: unlocked device, using the owner's renderer", p)
		}
	}
	if *parallel {
		switch {
		case !*selftest || *script != "":
			fail("--parallel goes with --selftest or --cts")
		case *parts != "":
			fail("--parallel runs every part: not with --parts")
		}
		p := parallelRun{self: run, args: withoutFlag(os.Args[1:], "parallel"), script: shell.SelftestScript,
			snapDir: *snapDir, pixelDir: *pixelDir, junit: *junit, cts: *ctsPath, printPNG: *printPNG, out: os.Stdout,
			judge: *baselines != "" && !*uncomparedOK && !*updateBaselines}
		if *updateBaselines && *baselines != "" {
			b, err := shell.LoadBaselines(*baselines, dev.ID)
			if err != nil {
				fail("--baselines: " + err.Error())
			}
			if *gui != "" {
				b.PixelDir = *pixelDir
			}
			p.record = b
		}
		if *ctsPath != "" {
			p.script += "\n" + shell.CTSScript
		}
		if *extra != "" {
			text, err := withExtra(p.script, *extra)
			if err != nil {
				fail("--extra: " + err.Error())
			}
			p.script = text
		}
		if *only != "" {
			re, err := regexp.Compile(*only)
			if err != nil {
				fail("--only: " + err.Error())
			}
			p.only = re
		}
		if !p.run() {
			os.Exit(1)
		}
		return
	}
	var svcs *services
	tmpDir := ""
	if !useSystem {
		base := *simDir
		crashBase := ""
		if headless && resumeBase == "" && *resumeAt != "" {
			crashBase = shell.ResumeBase(*resumeAt)
			if filepath.Dir(crashBase) != filepath.Clean(os.TempDir()) || !strings.HasPrefix(filepath.Base(crashBase), "phone-selftest-") {
				crashBase = ""
			}
		}
		switch {
		case headless && resumeBase != "":
			// The previous Shell's services are still running there.
			defer os.RemoveAll(resumeBase)
			base, tmpDir = resumeBase, resumeBase
		case crashBase != "":
			// A Shell systemd started again after a crash (shell-crash):
			// its services went with the old one, the state stays.
			defer os.RemoveAll(crashBase)
			base, tmpDir = crashBase, crashBase
		case headless:
			tmp, err := os.MkdirTemp("", "phone-selftest-")
			if err != nil {
				fail(err.Error())
			}
			defer os.RemoveAll(tmp)
			base, tmpDir = tmp, tmp
		}
		// persist stands for the phone's state partition, which a factory
		// reset's wipe does not reach (package wipe).
		runDir, stateDir, persistDir = filepath.Join(base, "run"), filepath.Join(base, "state"), filepath.Join(base, "persist")
		for _, d := range []string{runDir, stateDir, persistDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				fail(err.Error())
			}
		}
		if os.Geteuid() == 0 {
			// Sandboxed apps run under their own uid and must traverse to their data dir;
			// the developer account reaches dev.sock by name, as in /run/phone on a phone.
			_ = os.Chmod(base, 0o711)
			_ = os.Chmod(runDir, 0o711)
		}
		if resumeBase == "" || rebooted {
			// The early boot's wipe a factory reset asked for, before any
			// service starts (on a phone yocto's data-wipe does it).
			if did, err := bootState(filepath.Join(*prefix, "bin"), *crypt, runDir, stateDir, persistDir, rebooted, os.Stdout); err != nil {
				fail(err.Error())
			} else if did {
				fmt.Println("phone-shell: factory reset: the state is erased but for the device's identity")
			}
			var err error
			if svcs, err = startServices(filepath.Join(*prefix, "bin"), runDir, stateDir, privateModem(sku, headless), privateAudio(sku, headless), compare, *scale); err != nil {
				fail(err.Error())
			}
			defer svcs.stop()
			if *ctsPath != "" {
				provision(runDir)
			}
		}
	}
	// The developer machine's restart (a factory reset): the apps and the
	// services stop and the program starts over in place, where the new
	// boot's wipe comes before the services start again; a selftest goes on
	// after the line it stood at. A phone restarts through systemd.
	var restart func()
	var reboot func()
	if !useSystem {
		reboot = func() { restart() }
	}
	logf, _ := os.OpenFile(filepath.Join(runDir, "shell.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if *gui != "" && !headless && *preview == "" {
		shell.ScreenLog = os.Stderr
	}
	// The built-in input method (used while phone-imed is down) maps the
	// same compiled dictionary.
	ime.SetDictPath(filepath.Join(*prefix, "share", "phone", "ime.dict"))
	fdStore := os.Getenv("PHONE_FDSTORE") == "1" && os.Getenv("NOTIFY_SOCKET") != ""
	if headless && resumeFile == "" && *resumeAt != "" {
		if _, err := os.Stat(*resumeAt); err == nil {
			resumeFile = *resumeAt
		}
	}
	if *selftest && *script == "" && resumeFile == "" {
		shell.SettingsBackAtStart(stateDir, log.New(os.Stdout, "phone-shell: ", 0).Printf)
	}
	core, err := shell.New(shell.Config{
		W: W, H: H, Keypad: *keypad,
		AppsDir:   filepath.Join(*prefix, "share", "phone", "apps"),
		AppBinDir: filepath.Join(*prefix, "lib", "phone", "bin"),
		RunDir:    runDir, StateDir: stateDir, Log: logf, AppEnv: append(appEnv(runDir, *scale, compare), extraEnv...), ExtraAppsDirs: appsDirs(*ctsPath, *prefix, extraApps),
		DevApp: *devApp, DevRunner: runner, DevKeysDir: *devKeys,
		SKU: sku, UpdateURL: os.Getenv("PHONE_UPDATE_URL"), UpdateKey: os.Getenv("PHONE_UPDATE_KEY"),
		AccountURL: os.Getenv("PHONE_ACCOUNT_SERVER"), FamilyKey: os.Getenv("PHONE_FAMILY_KEY"),
		// Slow emulation must not look like a stuck app.
		ANRAfter: time.Duration(max(1, *scale)) * 5 * time.Second,
		FDStore:  fdStore,
		// The scripts' cases call the demo contacts, on the device too.
		DemoContacts: headless,
		PersistDir:   persistDir,
		Reboot:       reboot,
		Setup:        !headless,
	})
	if err != nil {
		fail(err.Error())
	}
	if *stayOn {
		core.StayOn()
	}
	if *noHaptics {
		core.NoHaptics()
	}
	core.KeepCrashOutput()
	var selftestRun *shell.Runner
	// startOver is the restart; a selftest goes on from resume, from the
	// state keep has (--keep-going) when it is given.
	startOver := func(resume string, keep *shell.StateCopy) {
		env := []string{rebootEnv + "=1"}
		if selftestRun != nil {
			env = append(env, "PHONE_RESUME="+resume, "PHONE_RESUME_BASE="+tmpDir)
			if selftestRun.GUI != nil {
				selftestRun.GUI.Close()
			}
		}
		fmt.Println("phone-shell: restarting the phone")
		_ = os.Stdout.Sync()
		core.Shutdown()
		if svcs != nil {
			svcs.stop()
		} else if *keepGoing {
			stopChildren()
		}
		if keep != nil {
			st, err := keep.Restore()
			if err != nil {
				fmt.Println("phone-shell: the state is as the failed case left it:", err)
			} else {
				fmt.Println("phone-shell: the state is as the failed case found it:", st)
			}
		}
		fail("restart: " + shell.ExecFresh(run, os.Args, env).Error())
	}
	restart = func() {
		resume := ""
		if selftestRun != nil {
			var err error
			if resume, err = selftestRun.SaveResume(); err != nil {
				fmt.Println("phone-shell: restart:", err)
			}
		}
		startOver(resume, nil)
	}
	stopTrace := func() {}
	if p := os.Getenv("PHONE_SHELL_TRACE"); p != "" {
		os.Unsetenv("PHONE_SHELL_TRACE")
		if stopTrace, err = shell.StartGoTrace(p); err != nil {
			fail("PHONE_SHELL_TRACE: " + err.Error())
		}
		defer stopTrace()
	}
	defer core.Shutdown()
	if *profile != "" {
		t, err := core.StartTrace(*profile)
		if err != nil {
			fail(err.Error())
		}
		defer t.Close()
	}
	if factoryUnit != nil {
		core.EnterFactory(factoryUnit, nil)
	}
	core.Adopt(inherited)
	if *devApp != "" && !headless {
		core.LaunchDev()
	}
	// phone-shell --dump asks the running shell for its state.
	_ = os.WriteFile(shell.PIDPath(runDir), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	// A stop (systemd, timeout) ends the apps through the shell: on the phone
	// they are in scopes of their own, which the unit's stop does not reach.
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	go func() {
		<-term
		core.Terminate()
		stopTrace()
		os.Exit(143)
	}()
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, syscall.SIGUSR1)
	go func() {
		for range usr1 {
			core.Post(func() {
				if err := core.WriteDump(); err != nil {
					fmt.Fprintln(os.Stderr, "phone-shell: dump:", err)
				}
			})
		}
	}()
	// kario run -watch: a new build of the developer's app is ready.
	if *devApp != "" {
		usr2 := make(chan os.Signal, 1)
		signal.Notify(usr2, syscall.SIGUSR2)
		go func() {
			for range usr2 {
				core.Post(core.ReloadDev)
			}
		}()
	}

	if *pagesFile != "" {
		status := renderPages(core, *gui, dev, *pagesFile, *pixelDir, *skin)
		core.Shutdown()
		if svcs != nil {
			svcs.stop()
		}
		if tmpDir != "" {
			os.RemoveAll(tmpDir)
		}
		os.Exit(status)
	}
	if headless {
		text := shell.SelftestScript
		if *ctsPath != "" {
			text += "\n" + shell.CTSScript
		}
		if *script != "" {
			b, err := os.ReadFile(*script)
			if err != nil {
				fail(err.Error())
			}
			text = string(b)
		}
		if *extra != "" {
			var err error
			if text, err = withExtra(text, *extra); err != nil {
				fail("--extra: " + err.Error())
			}
		}
		var ran, allParts []string
		if *parts != "" {
			if *script != "" {
				fail("--parts goes with --selftest or --cts, not --script")
			}
			var err error
			if allParts, err = shell.ScriptParts(text); err != nil {
				fail("--parts: " + err.Error())
			}
			ran = strings.Split(*parts, ",")
			if text, err = shell.SelectParts(text, ran); err != nil {
				fail("--parts: " + err.Error())
			}
		}
		fmt.Printf("phone-shell selftest: screen %dx%d, services in %s, push over %s\n", W, H, runDir,
			map[bool]string{true: "TLCP (SM2/SM4)", false: "TLS 1.3"}[os.Getenv("PHONE_PUSH_TLCP") == "1"])
		if svcs != nil {
			fmt.Println("phone-shell selftest: the services' oom_score_adj:", svcs.oomScores())
		}
		r := &shell.Runner{C: core, SnapDir: *snapDir, Out: os.Stdout, Scale: *scale, CanReboot: reboot != nil}
		selftestRun = r
		if *baselines != "" {
			b, err := shell.LoadBaselines(*baselines, dev.ID)
			if err != nil {
				fail("--baselines: " + err.Error())
			}
			b.Update, b.Images = *updateBaselines, *baselineImages
			// A part of a parallel run: the parent judges the whole run.
			b.UncomparedOK, b.Parts = *uncomparedOK || os.Getenv(partResultEnv) != "", *parts != ""
			if *gui != "" {
				b.PixelDir = *pixelDir
			}
			r.Baselines = b
		}
		if *only != "" {
			re, err := regexp.Compile(*only)
			if err != nil {
				fail("--only: " + err.Error())
			}
			r.Only = re
		}
		r.Restart = func(resume string) error {
			_ = os.Stdout.Sync()
			return core.ExecHandoff(run, os.Args, []string{"PHONE_RESUME=" + resume, "PHONE_RESUME_BASE=" + tmpDir})
		}
		if svcs != nil {
			r.KillService = svcs.kill
		}
		if *keepGoing {
			if reboot == nil {
				fail("--keep-going starts the Shell's own services over: not with --services system")
			}
			r.Keep = &shell.StateCopy{Dirs: []string{stateDir, persistDir}, Dir: filepath.Join(tmpDir, "case-start")}
			r.KeepGoing = func(resume string) error {
				dumpLogs(runDir)
				startOver(resume, r.Keep)
				return nil
			}
		}
		r.ResumeFile, r.Base = *resumeAt, tmpDir
		if resumeFile != "" {
			res, err := shell.LoadResume(resumeFile)
			if err != nil {
				fail("resume: " + err.Error())
			}
			_ = os.Remove(resumeFile)
			r.Resume = res
		}
		if *gui != "" {
			args := []string{"--headless"}
			if *pixelDir != "" {
				args = append(args, "--snap-dir", *pixelDir)
			}
			if steps := os.Getenv(shell.MotionStepsEnv); steps != "" && r.Resume == nil {
				_ = os.Remove(steps)
			}
			if *skin {
				args = append(args, "--skin")
			}
			w, err := shell.WatchRenderer(core, dev, *gui, "", args...)
			if err != nil {
				fail("pixel renderer: " + err.Error())
			}
			g := w.G
			r.GUI, r.Watch = g, w
			fmt.Printf("pixel renderer: %s (%s, %s), %s %dx%d\n", g.Info(), *gui, g.Info().Proto, dev.ID, dev.Width, dev.Height)
		}
		// The stress run's phone.watch-loop=1: where the loop (the run's
		// steps and the events between them) stands when it sticks.
		if os.Getenv("PHONE_WATCH_LOOP") == "1" {
			core.WatchLoopLines()
		}
		ok := r.Run(text)
		if *junit != "" {
			if err := shell.WriteJUnit(*junit, "phone-selftest", r.Cases); err != nil {
				fmt.Println("junit:", err)
			}
		}
		if path := os.Getenv(partResultEnv); path != "" {
			if err := writePartResult(path, r); err != nil {
				fmt.Println("phone-shell:", err)
			}
		}
		if *ctsPath != "" {
			rep := core.CompatReport(r.Cases, ok)
			if ran != nil {
				rep.OfParts(ran, allParts, ok)
			}
			if err := core.SignReport(&rep); err != nil {
				fmt.Println("cts: signing the report:", err)
			}
			raw, _ := json.MarshalIndent(rep, "", "  ")
			if err := os.WriteFile(*ctsPath, raw, 0o644); err != nil {
				fmt.Println("cts:", err)
			}
			// The prototype's device root is made on the device; production
			// devices chain to the certifier's root provisioned at the factory.
			if root, err := os.ReadFile(keystore.RootPubPath(stateDir)); err == nil {
				_ = os.WriteFile(*ctsPath+".root", root, 0o644)
				fmt.Printf("PHONE-CTS-ROOT: %s\n", strings.Join(strings.Fields(string(root)), " "))
			}
			if ran != nil {
				fmt.Printf("PHONE-CTS: %s, capabilities %s exercised in the parts %s (a part's report passes only with the others')", rep.PartResult, rep.Coverage, strings.Join(ran, ","))
			} else {
				fmt.Printf("PHONE-CTS: %s, capabilities %s exercised", rep.Result, rep.Coverage)
			}
			if len(rep.Skipped) > 0 {
				fmt.Printf(", skipped with their cases: %s", strings.Join(slices.Sorted(maps.Keys(rep.Skipped)), " "))
			}
			if len(rep.Uncovered) > 0 && ran == nil {
				fmt.Printf(", never called: %s", strings.Join(rep.Uncovered, " "))
			}
			fmt.Println()
			for _, name := range slices.Sorted(maps.Keys(rep.Skipped)) {
				fmt.Printf("PHONE-CTS-SKIPPED: %s: %s\n", name, rep.Skipped[name])
			}
			ok = ok && (ran != nil || rep.Result == "PASS")
		}
		if os.Getenv(partResultEnv) == "" {
			fmt.Println("PHONE-LATE-PAGES:", shell.LateReport(core.LatePages()))
		}
		if r.GUI != nil {
			fmt.Println("PHONE-GUI-FRAMES:", r.GUI.Stats())
			r.GUI.Close()
			if steps := os.Getenv(shell.MotionStepsEnv); steps != "" {
				if rep, err := shell.MotionReport(steps); err == nil {
					fmt.Println("PHONE-GUI-MOTION:", rep)
				}
				ok = !reportUnsettled(os.Stdout, steps) && ok
			}
			printSnapshots(os.Stdout, *pixelDir, *printPNG)
		}
		core.Shutdown()
		if svcs != nil {
			svcs.stop()
		}
		if !ok {
			dumpLogs(runDir)
			if dir := os.Getenv(logsEnv); dir != "" {
				if err := keepLogs(runDir, dir); err != nil {
					fmt.Println("phone-shell: keeping the logs:", err)
				}
			}
			if tmpDir != "" {
				os.RemoveAll(tmpDir)
			}
			os.Exit(1)
		}
		return
	}

	if *gui != "" && *preview != "" {
		runPreview(core, *gui, dev, *preview, *skin)
		return
	}
	if *gui != "" {
		if err := runGUI(core, *gui, *guiFallback, dev, *healthFile); err != nil {
			// The apps outlive a Shell that gave up on its renderer, as
			// they do its crash: the next Shell takes them over from the
			// fd store (docs/23-renderer-protocol.md §1).
			if !fdStore {
				core.Shutdown()
			}
			fail("pixel renderer: " + err.Error())
		}
		return
	}
	p := tea.NewProgram(&model{c: core}, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fail(err.Error())
	}
}

// reportUnsettled prints the frames of the steps file whose motion never
// settled and reports whether there were any: they fail the selftest.
func reportUnsettled(w io.Writer, steps string) bool {
	moving, err := shell.MotionUnsettled(steps)
	if err != nil || len(moving) == 0 {
		return false
	}
	fmt.Fprintf(w, "PHONE-GUI-UNSETTLED: the motion never settled on %s\n", strings.Join(moving, "; "))
	return true
}

// printSnapshots lets an emulator run hand PNGs to the host over the serial
// console (the device image has no base64 tool), each as the console file
// <name>.png in base64, and a flip's outer display beside it as the
// renderer wrote it (<name>.outer.pbm, 1-bit), where there is one.
func printSnapshots(w io.Writer, dir, names string) {
	if names == "" {
		return
	}
	for _, n := range strings.Split(names, ",") {
		raw, err := os.ReadFile(filepath.Join(dir, n+".png"))
		if err != nil {
			fmt.Fprintf(w, "PHONE-PNG-MISSING %s: %v\n", n, err)
			continue
		}
		printFile(w, n+".png", base64Lines(raw), true)
		if raw, err := os.ReadFile(filepath.Join(dir, n+".outer.pbm")); err == nil {
			printFile(w, n+".outer.pbm", base64Lines(raw), true)
		}
	}
}

// base64Lines is raw in base64, in lines of 76.
func base64Lines(raw []byte) []string {
	enc := base64.StdEncoding.EncodeToString(raw)
	var lines []string
	for len(enc) > 0 {
		k := min(len(enc), 76)
		lines = append(lines, enc[:k])
		enc = enc[k:]
	}
	return lines
}

// printFile writes lines to w as the console file name, in the format of
// the image's console-file (the kernel can print a line of its own inside
// any line on the console; yocto/qemu-console.py takes it out where the
// sums then hold): each line in one write with its number and Adler-32,
// then their count and the Adler-32 of them all, each with its newline;
// b64 tells the host to decode them.
func printFile(w io.Writer, name string, lines []string, b64 bool) {
	whole := adler32.New()
	for i, l := range lines {
		io.WriteString(whole, l+"\n")
		fmt.Fprintf(w, "PHONE-FILE %s %d %08x %s\n", name, i+1, adler32.Checksum([]byte(l)), l)
	}
	enc := ""
	if b64 {
		enc = " base64"
	}
	fmt.Fprintf(w, "PHONE-FILE-END %s %d %08x%s\n", name, len(lines), whole.Sum32(), enc)
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func deviceIDs() string {
	var ids []string
	for _, d := range shell.Devices {
		ids = append(ids, d.ID)
	}
	return strings.Join(ids, " | ")
}

// runGUI is the device mode: no terminal; the pixel renderer owns the display
// and the keys, the shell sends it a frame whenever something changed. It
// returns the error once RunFrames gives up on the renderer: the Shell
// then exits failed, which is what phone-display.service restarts.
func runGUI(core *shell.Core, path, fallback string, dev shell.Device, health string) error {
	shell.GUIStderr = os.Stderr
	w, err := shell.WatchRenderer(core, dev, path, fallback)
	if err != nil {
		fail("pixel renderer: " + err.Error())
	}
	defer func() { w.G.Close() }()
	fmt.Println("PHONE-GUI-READY", dev.ID, w.G.Info().String(), "["+strings.Join(w.G.Info().Features, " ")+"]")
	core.OnInput = func(kind, name string, added bool) {
		state := "removed"
		if added {
			state = "added"
		}
		fmt.Println("PHONE-GUI-INPUT", kind, state, name)
	}
	core.RestartBoot()
	core.CheckHealth(health, w.G.Info().String())
	core.WatchLoop()
	var gone error
	w.RunFrames(func(err error) {
		if err != nil {
			fmt.Println("PHONE-GUI-EXIT:", err)
			gone = err
			return
		}
		fmt.Println("PHONE-GUI-RESTARTED", w.G.Info().String())
	})
	return gone
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "phone-shell:", msg)
	os.Exit(2)
}

type model struct {
	c    *shell.Core
	w, h int
}

type evMsg func()

func (m *model) wait() tea.Cmd {
	return func() tea.Msg { return evMsg(<-m.c.Events()) }
}

func (m *model) Init() tea.Cmd { return m.wait() }

var keymap = map[tea.KeyType]string{
	tea.KeyUp: shell.KeyUp, tea.KeyDown: shell.KeyDown, tea.KeyLeft: shell.KeyLeft, tea.KeyRight: shell.KeyRight,
	tea.KeyEnter: shell.KeyEnter, tea.KeyEsc: shell.KeyEsc, tea.KeyTab: shell.KeyTab, tea.KeyF1: shell.KeyTab,
	tea.KeyBackspace: shell.KeyBackspace, tea.KeyF2: shell.KeyF2, tea.KeyF3: shell.KeyF3, tea.KeyF4: shell.KeyF4, tea.KeyF5: shell.KeyCall,
	tea.KeyF6: shell.KeyIME, tea.KeyCtrlAt: shell.KeyIME, tea.KeyF7: shell.KeySym,
	tea.KeyF8: shell.KeyVolDown, tea.KeyF9: shell.KeyVolUp,
	tea.KeyF10: shell.KeyPlayPause, tea.KeyF11: shell.KeyPrevTrack, tea.KeyF12: shell.KeyNextTrack,
	tea.KeyHome: shell.KeyFirst, tea.KeyEnd: shell.KeyLast, tea.KeyPgUp: shell.KeyPageUp, tea.KeyPgDown: shell.KeyPageDown,
	tea.KeyDelete: shell.KeyDelete, tea.KeyCtrlX: shell.KeyCut, tea.KeyCtrlV: shell.KeyPaste, tea.KeyCtrlA: shell.KeySelectAll,
	tea.KeyCtrlZ: shell.KeyUndo,
}

// shiftKeys select text (Ctrl+C stays the terminal's quit: Copy is in the
// options menu).
var shiftKeys = map[tea.KeyType]string{
	tea.KeyShiftLeft: shell.KeyLeft, tea.KeyShiftRight: shell.KeyRight, tea.KeyShiftUp: shell.KeyUp, tea.KeyShiftDown: shell.KeyDown,
	tea.KeyShiftHome: shell.KeyFirst, tea.KeyShiftEnd: shell.KeyLast,
}

// ctrlKeys move the caret a word at a time, with Shift selecting.
var ctrlKeys = map[tea.KeyType]shell.Key{
	tea.KeyCtrlLeft: {Name: shell.KeyLeft, Ctrl: true}, tea.KeyCtrlRight: {Name: shell.KeyRight, Ctrl: true},
	tea.KeyCtrlShiftLeft: {Name: shell.KeyLeft, Ctrl: true, Shift: true}, tea.KeyCtrlShiftRight: {Name: shell.KeyRight, Ctrl: true, Shift: true},
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC {
			m.c.Shutdown()
			return m, tea.Quit
		}
		if name, ok := keymap[msg.Type]; ok && msg.Alt && (name == shell.KeyVolDown || name == shell.KeyVolUp) {
			// A terminal cannot press both volume keys at once: Alt+F8 is
			// the accessibility shortcut, Alt+F9 the shortcut held.
			m.c.Press(shell.Key{Name: shell.KeyA11y, Long: name == shell.KeyVolUp})
		} else if ok {
			// Alt+Backspace is the held Backspace (a word at a time).
			m.c.Press(shell.Key{Name: name, Long: msg.Alt && name == shell.KeyBackspace})
		} else if name, ok := shiftKeys[msg.Type]; ok {
			m.c.Press(shell.Key{Name: name, Shift: true})
		} else if k, ok := ctrlKeys[msg.Type]; ok {
			m.c.Press(k)
		} else if msg.Type == tea.KeyRunes && msg.Alt {
			// A terminal has no long press; Alt+key stands in for it.
			m.c.Press(shell.LongRunes(string(msg.Runes)))
		} else if msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace {
			m.c.Press(shell.Runes(string(msg.Runes)))
		}
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case evMsg:
		msg()
		return m, m.wait()
	}
	return m, nil
}

// help is the key line under the phone, in the language in force; a narrow
// terminal drops what follows " /".
func help() string {
	return tr.T("Enter=OK Esc=back Tab=options F2=right soft key F3=tasks F4=home F6=Zh/En F7=symbols Alt+key=long press /commands ^C=quit")
}

func (m *model) View() string {
	dev := m.c.Render()
	if m.w < dev.W+2 || m.h < dev.H+2 {
		return dev.ANSI()
	}
	term := cv.New(m.w, m.h, cv.Style{FG: cv.RGB{120, 120, 130}, BG: cv.RGB{0, 0, 0}})
	x0, y0 := (m.w-dev.W-2)/2, max(0, (m.h-dev.H-3)/2)
	term.Box(x0, y0, dev.W+2, dev.H+2, cv.Style{FG: cv.RGB{90, 92, 105}, BG: cv.RGB{0, 0, 0}}, false)
	term.Blit(x0+1, y0+1, dev)
	if y0+dev.H+2 < m.h {
		h := help()
		if cv.StringWidth(h) > m.w {
			h = strings.SplitN(h, " /", 2)[0]
		}
		term.Text(max(0, (m.w-cv.StringWidth(h))/2), y0+dev.H+2, h, cv.Style{FG: cv.RGB{110, 112, 125}, BG: cv.RGB{0, 0, 0}}, m.w)
	}
	return term.ANSI()
}

// provision does what the factory does before a device is certified: a CA
// standing in for the certifier's (in the run directory) signs the private
// keystore's device certificate, so the compatibility report chains to the
// certifier's root rather than to a root made on the device.
func provision(runDir string) {
	ca, err := keystore.LoadCA(filepath.Join(runDir, "factory-ca"))
	if err != nil {
		fail("provisioning: " + err.Error())
	}
	sock := filepath.Join(runDir, svc.KeystoredSock)
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	id, err := keystore.Provision(ca, sock)
	if err != nil {
		fail("provisioning: " + err.Error())
	}
	fmt.Printf("PHONE-PROVISIONED: %s, certified by the factory CA %s\n", id, ca.Root)
}

// dumpRunning signals the shell running on the device and prints the state
// it writes.
func dumpRunning(runDir string) int {
	raw, err := os.ReadFile(shell.PIDPath(runDir))
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-shell: no running shell:", err)
		return 1
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	before, _ := os.Stat(shell.DumpPath(runDir))
	if err := syscall.Kill(pid, syscall.SIGUSR1); err != nil {
		fmt.Fprintln(os.Stderr, "phone-shell:", err)
		return 1
	}
	for i := 0; i < 60; i++ {
		time.Sleep(50 * time.Millisecond)
		st, err := os.Stat(shell.DumpPath(runDir))
		if err == nil && (before == nil || st.ModTime().After(before.ModTime())) {
			out, _ := os.ReadFile(shell.DumpPath(runDir))
			os.Stdout.Write(out)
			fmt.Println()
			return 0
		}
	}
	fmt.Fprintln(os.Stderr, "phone-shell: the shell did not answer")
	return 1
}

// callService makes one call on the service at sock, args its method and
// its parameters (JSON; none: null), and prints the answer, the service's
// refusal ("error: ...") or why the socket did not open ("not connected:
// ..."); 0 when it answered.
func callService(sock string, args []string, out io.Writer) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(out, "phone-shell --service-call <socket> <method> [<parameters as JSON>]")
		return 2
	}
	params := json.RawMessage("null")
	if len(args) == 2 {
		if !json.Valid([]byte(args[1])) {
			fmt.Fprintf(out, "not JSON: %s\n", args[1])
			return 2
		}
		params = json.RawMessage(args[1])
	}
	cl, err := wire.Dial(sock)
	if err != nil {
		fmt.Fprintf(out, "not connected: %v\n", err)
		return 1
	}
	defer cl.Close()
	var res json.RawMessage
	if err := cl.CallTimeout(args[0], params, &res, 30*time.Second); err != nil {
		fmt.Fprintf(out, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "%s\n", res)
	return 0
}

// goServiceSocks are the sockets of the services written in Go, which
// answer wire.GoRuntime (telephonyd is C++).
var goServiceSocks = []string{svc.MediadSock, svc.KeystoredSock, svc.AudiodSock, svc.ImedSock, svc.NfcdSock,
	svc.SmsdSock, svc.DisplaydSock, svc.PushdSock}

// printServiceGoroutines writes "pid goroutines" for each Go service that
// answers on its socket in runDir within a second.
func printServiceGoroutines(runDir string, out io.Writer) {
	for _, sock := range goServiceSocks {
		cl, err := wire.Dial(filepath.Join(runDir, sock))
		if err != nil {
			continue
		}
		var st wire.GoStats
		if cl.CallTimeout(wire.GoRuntime, nil, &st, time.Second) == nil {
			fmt.Fprintf(out, "%d %d\n", st.PID, st.Goroutines)
		}
		cl.Close()
	}
}

// pushCluster makes the gateway cluster's shared secret and server identity
// (TLS or TLCP, as pushTransport picks), once.
func pushCluster(tlsDir, keyFile string) error {
	if _, err := os.Stat(keyFile); err != nil {
		k := make([]byte, 32)
		if _, err := rand.Read(k); err != nil {
			return err
		}
		if err := os.WriteFile(keyFile, []byte(base64.StdEncoding.EncodeToString(k)+"\n"), 0o600); err != nil {
			return err
		}
	}
	var err error
	if os.Getenv("PHONE_PUSH_TLCP") == "1" {
		_, err = push.GatewayTLCP(tlsDir, "127.0.0.1", "localhost")
	} else {
		_, err = push.GatewayTLS(tlsDir, "127.0.0.1", "localhost")
	}
	return err
}

// pushTransport: the simulated gateway speaks TLCP (TLS on the SM
// algorithms) when PHONE_PUSH_TLCP=1, as the device image sets, TLS 1.3
// otherwise; the device side follows the certificate it pins.
func pushTransport() string {
	return "--tlcp=" + strconv.FormatBool(os.Getenv("PHONE_PUSH_TLCP") == "1")
}
