// phone-storesrv is the simulated store backend devices are tested against,
// next to the device like phone-pushgw: the open core (package appstore)
// with a shared staff token, simulated payments and, given one, a developer
// agreement developers accept (--agreement-*), nothing more. It
// knows a buyer by the account service's assertion, trusting the account
// services whose roots are in --account-roots; --header-accounts instead
// takes the account name the request says, which anyone can forge. It
// posts the developers' notices to their notice URLs at public addresses
// (--notice-private: at loopback and private ones too). The store a phone
// maker runs is built on the same core.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/appstore"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/push"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"golang.org/x/sys/unix"
)

func main() {
	if os.Getenv(reapEnv) != "" {
		os.Exit(reap(os.Args[1:]))
	}
	listen := flag.String("listen", "127.0.0.1:8793", "address to serve on")
	addrFile := flag.String("addr-file", "", "write the base URL here once listening")
	dir := flag.String("data", "/var/lib/phone-storesrv", "store root key, packages and state")
	rootOut := flag.String("root-out", "", "also write the store root's public key here (a device trusts it)")
	adminFile := flag.String("admin-token-file", "", "the staff token (made on first start if missing)")
	review := flag.String("review", "", "phone-review, to run the runtime review on each submission that passes the checks (none: no runtime review)")
	reviewPrefix := flag.String("review-prefix", "", "the staged system phone-review drives apps in (default its own)")
	reviewSeconds := flag.Int("review-seconds", appreview.DefaultSeconds, "how long the runtime review drives an app on each form factor")
	reviewNet := flag.String("review-net", appreview.NetSink, "the runtime review's network: sink or forward")
	reviewWorkers := flag.Int("review-workers", 1, "runtime reviews at once")
	reviewCgroup := flag.String("review-cgroup", "", "with -review: a delegated cgroup v2 directory holding no process, where each review gets a group bounded by -review-memory and -review-pids (none: no cgroup)")
	reviewMemory := flag.Int64("review-memory", appreview.DefaultMemoryMB, "a runtime review's memory in MiB (with -review-cgroup)")
	reviewPids := flag.Int64("review-pids", appreview.DefaultPids, "a runtime review's processes and threads")
	gw := flag.String("gateway", "", "push gateway URLs, comma-separated, to push phones to sync on system.store (none, nor --gateway-file: no pushes)")
	gwFile := flag.String("gateway-file", "", "read the push gateway URLs from these files, comma-separated")
	gwCert := flag.String("gateway-cert", "", "pin the push gateway's TLS certificate (PEM)")
	accountRoots := flag.String("account-roots", "", "the account services' roots (<service>.pub), read again at each purchase's request: whose assertions name the buyer") // const-check: ok (the flag's name, not the run directory)
	origin := flag.String("origin", "", "this store's origin as phones reach it, which an assertion must name (default: the address it serves on)")
	headerAccounts := flag.Bool("header-accounts", false, "simulator only: take the account name a request says (X-Kario-Account), which anyone can forge, instead of an assertion")
	noticeCA := flag.String("notice-ca", "", "also trust the PEM certificates in this file for the developers' notice URLs (a test server's own)")
	noticePrivate := flag.Bool("notice-private", false, "simulator only: also post notices to loopback and private addresses (a developer's server on this machine or network)")
	var agreement appstore.Agreement
	flag.StringVar(&agreement.ID, "agreement-id", "", "the developer agreement in force, which developers accept to submit and change products: its id (none: the store asks for no agreement)")
	flag.StringVar(&agreement.Version, "agreement-version", "", "with --agreement-id: its version")
	flag.StringVar(&agreement.SHA256, "agreement-sha256", "", "with --agreement-id: the SHA-256 of its text, in hex")
	flag.StringVar(&agreement.URL, "agreement-url", "", "with --agreement-id: where developers read it")
	transition := flag.Duration("agreement-transition", 30*24*time.Hour, "how long after a version comes into force a developer who has not accepted it may still submit and change products")
	flag.Parse()
	log.SetPrefix("phone-storesrv: ")
	if *headerAccounts && (*accountRoots != "" || *origin != "") {
		log.Fatal("--header-accounts takes no --account-roots or --origin")
	}
	if *review != "" && *reviewCgroup == "" {
		log.Fatal("--review needs --review-cgroup: a delegated cgroup v2 directory, or none")
	}
	store, err := appstore.Open(*dir)
	if err != nil {
		log.Fatal(err)
	}
	if *rootOut != "" {
		if err := os.MkdirAll(filepath.Dir(*rootOut), 0o755); err != nil {
			log.Fatal(err)
		}
		if err := statefile.Write(*rootOut, []byte(appstore.PublicText(store)), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	admin := ""
	if *adminFile != "" {
		if raw, err := os.ReadFile(*adminFile); err == nil {
			admin = strings.TrimSpace(string(raw))
		} else {
			b := make([]byte, 24)
			_, _ = rand.Read(b)
			admin = hex.EncodeToString(b)
			if err := statefile.Write(*adminFile, []byte(admin+"\n"), 0o600); err != nil {
				log.Fatal(err)
			}
		}
	}
	s := appstore.New(*dir, store, admin)
	if agreement != (appstore.Agreement{}) {
		if err := s.SetAgreement(&agreement, *transition); err != nil {
			log.Fatal(err)
		}
	}
	// Simulated: money through SimPayments (paid with the staff's POST
	// /v1/sim/payments/<order>).
	s.Payments = appstore.NewSimPayments()
	if *gw != "" || *gwFile != "" {
		client, err := push.Client(*gwCert, 10*time.Second)
		if err != nil {
			log.Fatal(err)
		}
		s.Push = gatewayPush(client, *gw, *gwFile)
	}
	if s.NoticeHTTP, err = noticeClient(*noticeCA, *noticePrivate); err != nil {
		log.Fatal(err)
	}
	go func() {
		s.Reconcile()
		for {
			s.Renew()
			time.Sleep(time.Minute)
		}
	}()
	if *review != "" {
		s.Runtime = runtimeReview(*review, *reviewPrefix, filepath.Join(*dir, "store.pub"), *reviewSeconds, *reviewNet,
			3*time.Duration(*reviewSeconds)*time.Second+10*time.Minute, "-cgroup", *reviewCgroup,
			"-memory", strconv.FormatInt(*reviewMemory, 10), "-pids", strconv.FormatInt(*reviewPids, 10))
		s.RuntimeWorkers = *reviewWorkers
	}
	s.StartRuntime()
	s.StartNotices()
	// The apps in network namespaces of their own reach it at the service
	// address, which is then its origin too.
	ln, err := svc.Listen(*listen)
	if err != nil {
		log.Fatal(err)
	}
	url := "http://" + ln.Addr().String()
	if s.Accounts, err = accounts(*headerAccounts, *accountRoots, cmp.Or(*origin, url)); err != nil {
		log.Fatal(err)
	}
	// Whole: the Shell reads it as soon as it is there and hands apps what
	// it read for the whole run.
	if *addrFile != "" {
		if err := statefile.Write(*addrFile, []byte(url+"\n"), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	log.Printf("serving %s, %d apps published", url, len(s.Catalog()))
	log.Fatal(http.Serve(ln, s.Routes()))
}

// accounts is how the store knows a buyer, said in the log at start.
func accounts(header bool, roots, origin string) (appstore.Accounts, error) {
	if header {
		log.Print("WARNING: --header-accounts: a buyer is whoever the request says (X-Kario-Account); anyone can buy, sync " +
			"and refund as any account. A simulator only: never a store phones pay at.")
		return appstore.HeaderAccounts{}, nil
	}
	audience, err := licence.Origin(origin)
	if err != nil {
		return nil, err
	}
	if roots == "" {
		log.Printf("no --account-roots: no account service is trusted, nothing can be bought (assertions for %s)", audience)
	} else {
		log.Printf("buyers by the assertions of the account services in %s, for %s", roots, audience)
	}
	return &appstore.AssertAccounts{Audience: audience, Roots: func() map[string]keyset.Set {
		if roots == "" {
			return nil
		}
		return pkg.LoadRoots(roots)
	}}, nil
}

// noticeClient posts the developers' notices, trusting the system's roots
// and the certificates in caFile; private lets them go to loopback and
// private addresses too, which a store phones pay at never does.
func noticeClient(caFile string, private bool) (*http.Client, error) {
	var roots *x509.CertPool
	if caFile != "" {
		raw, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		if roots, err = x509.SystemCertPool(); err != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(raw) {
			return nil, fmt.Errorf("%s: no PEM certificate", caFile)
		}
	}
	if private {
		log.Print("--notice-private: notices go to loopback and private addresses too; a simulator only")
	}
	return appstore.NewNoticeClient(roots, private), nil
}

// gatewayPush posts the store's push to the first instance of the gateway
// cluster that takes it, as an app server does (docs/21); only the newest
// waits for a phone that is offline.
func gatewayPush(client *http.Client, gw, gwFile string) func(token, data string) error {
	return func(token, data string) error {
		gws, err := push.Gateways(gw, gwFile)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(push.Send{Token: token, Data: data, Collapse: "store-sync"})
		for _, g := range gws {
			res, perr := client.Post(g+"/v1/push", "application/json", bytes.NewReader(raw))
			if perr != nil {
				err = perr
				continue
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("push gateway: %s", res.Status)
			}
			return nil
		}
		return err
	}
}

// runtimeReview runs phone-review on a submission, with extra flags
// before the package, its report read back. It runs under a reaper (this
// program again, reapEnv), which ends every process it started when it
// ends, in sessions of their own too; one still running after timeout is
// ended so.
func runtimeReview(bin, prefix, root string, seconds int, network string, timeout time.Duration, extra ...string) func(string) (*appreview.Report, error) {
	return func(path string) (*appreview.Report, error) {
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		out, err := os.CreateTemp("", "phone-review-*.json")
		if err != nil {
			return nil, err
		}
		out.Close()
		defer os.Remove(out.Name())
		args := []string{bin, "-root", root, "-seconds", strconv.Itoa(seconds), "-net", network, "-out", out.Name()}
		if prefix != "" {
			args = append(args, "-prefix", prefix)
		}
		args = append(append(args, extra...), path)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, self, args...)
		cmd.Env = append(os.Environ(), reapEnv+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = reviewWaitDelay
		var stderr logTail
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("no report in %v", timeout)
			}
			return nil, fmt.Errorf("%s: %v: %s", filepath.Base(bin), err, stderr.String())
		}
		raw, err := os.ReadFile(out.Name())
		if err != nil {
			return nil, err
		}
		var rep appreview.Report
		if err := json.Unmarshal(raw, &rep); err != nil {
			return nil, fmt.Errorf("%s's report: %w", filepath.Base(bin), err)
		}
		return &rep, nil
	}
}

// reviewWaitDelay is how long a review ended for its time may take to end
// what it started.
const reviewWaitDelay = 10 * time.Second

// reapEnv has this program run phone-review (its arguments) as the reaper.
const reapEnv = "PHONE_STORESRV_REAP"

// reap runs phone-review (args) as the subreaper of all it starts: what
// is left when phone-review ends, or when this process is asked to end
// (SIGTERM, SIGINT), is killed, in sessions and process groups of its own
// too. It exits as phone-review did (128 and the signal when one ended
// it).
func reap(args []string) int {
	_ = os.Unsetenv(reapEnv)
	if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		fmt.Fprintln(os.Stderr, "phone-storesrv: subreaper:", err)
		return 1
	}
	if len(args) == 0 {
		return 2
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "phone-storesrv:", err)
		return 1
	}
	go func() {
		<-stop
		_ = cmd.Process.Kill()
	}()
	err := cmd.Wait()
	endChildren()
	if cmd.ProcessState == nil {
		fmt.Fprintln(os.Stderr, "phone-storesrv:", err)
		return 1
	}
	ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ws.ExitStatus()
}

// endChildren kills this process's children until it has none: as the
// subreaper it inherits what each one killed leaves.
func endChildren() {
	for {
		for _, pid := range children(os.Getpid()) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_, err := syscall.Wait4(-1, nil, 0, nil)
		if err == syscall.ECHILD {
			return
		}
	}
}

// children are the processes whose parent is pid.
func children(pid int) []int {
	dirs, _ := os.ReadDir("/proc")
	var kids []int
	for _, d := range dirs {
		n, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parentheses.
		s := string(raw)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
		if len(f) > 1 && f[1] == strconv.Itoa(pid) {
			kids = append(kids, n)
		}
	}
	return kids
}

// logTail keeps the end of phone-review's log, its whole run's: the
// error it ends with goes into the state and the staff's queue.
type logTail struct {
	b   []byte
	cut bool
}

const logTailSize = 4 << 10

func (t *logTail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > logTailSize {
		t.b, t.cut = t.b[len(t.b)-logTailSize:], true
	}
	return len(p), nil
}

func (t *logTail) String() string {
	s := string(t.b)
	if t.cut {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
		s = "... " + s
	}
	return strings.TrimSpace(s)
}
