package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kario-os/kario/appreview"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/licence"
	"github.com/kario-os/kario/ui"
	"golang.org/x/sys/unix"
)

// mainArgs has the test binary run the program with these arguments, one a
// line.
const mainArgs = "PHONE_STORESRV_TEST_ARGS"

// fakeReview has the test binary act as phone-review: "report" writes a
// report, "crash" panics after a long log, "slow" starts a child and never
// ends, "garbage" writes a report that is not JSON, "session" starts a
// child in a session of its own and ends with a report. fakeNote is a
// file it writes its arguments (and the slow and session ones their
// child's pid) to.
const (
	fakeReview = "PHONE_STORESRV_FAKE_REVIEW"
	fakeNote   = "PHONE_STORESRV_FAKE_NOTE"
)

func TestMain(m *testing.M) {
	if os.Getenv("PHONE_STORESRV_REAP") != "" {
		main()
		return
	}
	if args := os.Getenv(mainArgs); args != "" {
		os.Args = append(os.Args[:1], strings.Split(args, "\n")...)
		main()
		return
	}
	if mode := os.Getenv(fakeReview); mode != "" {
		os.Exit(fakePhoneReview(mode))
	}
	os.Exit(m.Run())
}

func fakePhoneReview(mode string) int {
	if mode == "sleep" {
		time.Sleep(time.Minute)
		return 0
	}
	note := os.Getenv(fakeNote)
	_ = os.WriteFile(note, []byte(strings.Join(os.Args[1:], " ")), 0o600)
	fs := flag.NewFlagSet("phone-review", flag.ContinueOnError)
	fs.String("root", "", "")
	fs.String("prefix", "", "")
	fs.Int("seconds", 0, "")
	fs.String("net", "", "")
	out := fs.String("out", "", "")
	if err := fs.Parse(os.Args[1:]); err != nil || fs.NArg() != 1 || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: phone-review -root store.pub [flags] app.phoneapp")
		return 2
	}
	switch mode {
	case "report":
		raw, _ := json.Marshal(appreview.Report{App: "org.example.todo", Version: "1.2", Verdict: appreview.Flag, MS: 31000,
			Reasons: []appreview.Reason{{Verdict: appreview.Flag, Kind: "crash", Text: "crashed at launch", Evidence: []string{"bar-t9"}}},
			Network: appreview.Network{Isolation: "namespace"}})
		_ = os.WriteFile(*out, raw, 0o600)
	case "crash":
		for i := range 2000 {
			fmt.Fprintf(os.Stderr, "review log line %d\n", i)
		}
		panic("the recorder fell over")
	case "slow":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), fakeReview+"=sleep")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_ = os.WriteFile(note, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		fmt.Fprintln(os.Stderr, "phone-review: driving the app")
		time.Sleep(time.Minute)
	case "garbage":
		_ = os.WriteFile(*out, []byte("phone-review: not a report\n"), 0o600)
	case "session":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), fakeReview+"=sleep")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		_ = os.WriteFile(note, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		raw, _ := json.Marshal(appreview.Report{App: "org.example.todo", Version: "1.2", Verdict: appreview.Clean})
		_ = os.WriteFile(*out, raw, 0o600)
	}
	return 0
}

// gone: the process ended (or is a zombie its new parent has not reaped).
func gone(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	s := string(raw)
	i := strings.LastIndexByte(s, ')')
	return i < 0 || i+2 >= len(s) || s[i+2] == 'Z' || s[i+2] == 'X'
}

// The store's runtime review runs phone-review and reads its report back:
// a report comes back whole; a crash, a review over its time (ended with
// the child it started) and a report that is not JSON are errors that
// name it and keep only the end of its log; no report file is left.
func TestRuntimeReview(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	note := filepath.Join(t.TempDir(), "note")
	t.Setenv(fakeNote, note)
	app := filepath.Join(t.TempDir(), "todo.phoneapp")
	bin := filepath.Base(os.Args[0])
	review := func(mode string, timeout time.Duration) (*appreview.Report, time.Duration, error) {
		t.Helper()
		t.Setenv(fakeReview, mode)
		start := time.Now()
		rep, err := runtimeReview(os.Args[0], "/opt/kario/usr", "/data/store/store.pub", 7, appreview.NetForward, timeout)(app)
		took := time.Since(start)
		if left, _ := filepath.Glob(filepath.Join(tmp, "phone-review-*")); len(left) != 0 {
			t.Errorf("%s: report files left: %v", mode, left)
		}
		return rep, took, err
	}

	rep, _, err := review("report", time.Minute)
	if err != nil || rep == nil || rep.Verdict != appreview.Flag || rep.App != "org.example.todo" || rep.MS != 31000 ||
		len(rep.Reasons) != 1 || rep.Reasons[0].Kind != "crash" || rep.Network.Isolation != "namespace" {
		t.Fatalf("report: %+v, %v", rep, err)
	}
	args, _ := os.ReadFile(note)
	if ok, _ := regexp.MatchString(`^-root /data/store/store\.pub -seconds 7 -net forward -out \S+/phone-review-\d+\.json -prefix /opt/kario/usr \S+/todo\.phoneapp$`, string(args)); !ok {
		t.Errorf("phone-review ran with %q", args)
	}

	_, _, err = review("crash", time.Minute)
	if err == nil || !strings.HasPrefix(err.Error(), bin+": exit status 2: ... ") || !strings.Contains(err.Error(), "panic: the recorder fell over") {
		t.Errorf("a crash: %v", err)
	} else if strings.Contains(err.Error(), "review log line 0\n") || len(err.Error()) > logTailSize+100 {
		t.Errorf("a crash keeps all of the log (%d bytes)", len(err.Error()))
	}

	_, took, err := review("slow", time.Second)
	if err == nil || !strings.Contains(err.Error(), bin+": no report in 1s: phone-review: driving the app") {
		t.Errorf("over its time: %v", err)
	}
	if took > 1*time.Second+reviewWaitDelay/2 {
		t.Errorf("a review over its time of 1s ended after %v", took)
	}
	if raw, _ := os.ReadFile(note); len(raw) > 0 {
		pid, _ := strconv.Atoi(string(raw))
		if pid > 0 {
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			for end := time.Now().Add(5 * time.Second); !gone(pid) && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			}
			if !gone(pid) {
				t.Errorf("the review's child %d outlived it", pid)
			}
		} else {
			t.Errorf("the slow review's note: %q", raw)
		}
	}

	_, _, err = review("garbage", time.Minute)
	if err == nil || !strings.HasPrefix(err.Error(), bin+"'s report: ") {
		t.Errorf("a report that is not JSON: %v", err)
	}
}

// What a review started is gone when it ends, a process in a session of
// its own too (out of its process group, which is all the store ended
// before, and then only for a review over its time).
func TestRuntimeReviewEndsItsSession(t *testing.T) {
	note := filepath.Join(t.TempDir(), "note")
	t.Setenv(fakeNote, note)
	t.Setenv(fakeReview, "session")
	rep, err := runtimeReview(os.Args[0], "", "/data/store/store.pub", 7, appreview.NetSink, time.Minute)(filepath.Join(t.TempDir(), "todo.phoneapp"))
	if err != nil || rep == nil || rep.Verdict != appreview.Clean {
		t.Fatalf("report: %+v, %v", rep, err)
	}
	raw, _ := os.ReadFile(note)
	pid, _ := strconv.Atoi(string(raw))
	if pid <= 0 {
		t.Fatalf("the review's note: %q", raw)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	for end := time.Now().Add(5 * time.Second); !gone(pid) && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if !gone(pid) {
		t.Errorf("the review's child %d, in a session of its own, outlived it", pid)
	}
}

// The address file appears whole, renamed into place: the Shell reads it as
// soon as it is there and hands apps what it read for the whole run. Made
// in place, it was there empty until the address was written, and on a
// busy machine the Shell read it then: the store app said it had no
// backend while the backend served (the pixel selftest's #part store,
// 2026-12-13).
func TestAddrFileAppearsWhole(t *testing.T) {
	run := t.TempDir()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Skipf("inotify: %v", err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	if _, err := unix.InotifyAddWatch(fd, run, unix.IN_CREATE|unix.IN_MOVED_TO); err != nil {
		t.Fatal(err)
	}
	addr := filepath.Join(run, "storesrv.addr")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), mainArgs+"="+strings.Join([]string{"--listen", "127.0.0.1:0", "--addr-file", addr, "--data", t.TempDir()}, "\n"))
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var raw []byte
	for end := time.Now().Add(30 * time.Second); len(raw) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no address in %s; the server's log:\n%s", addr, logs.String())
		}
		raw, _ = os.ReadFile(addr)
	}
	if !strings.HasPrefix(string(raw), "http://127.0.0.1:") || !strings.HasSuffix(string(raw), "\n") {
		t.Errorf("the address file holds %q", raw)
	}
	created, moved := false, false
	buf := make([]byte, 4096)
	for {
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for b := buf[:n]; len(b) >= unix.SizeofInotifyEvent; {
			mask, size := binary.NativeEndian.Uint32(b[4:]), int(binary.NativeEndian.Uint32(b[12:]))
			name := string(bytes.TrimRight(b[unix.SizeofInotifyEvent:unix.SizeofInotifyEvent+size], "\x00"))
			if name == filepath.Base(addr) {
				created = created || mask&unix.IN_CREATE != 0
				moved = moved || mask&unix.IN_MOVED_TO != 0
			}
			b = b[unix.SizeofInotifyEvent+size:]
		}
	}
	if created || !moved {
		t.Errorf("the address file was made in place (created %v, renamed into place %v): a reader can find it empty", created, moved)
	}
}

// serve runs the program with args: its base URL and its log's path.
func serve(t *testing.T, args ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	addr, logPath := filepath.Join(dir, "storesrv.addr"), filepath.Join(dir, "storesrv.log")
	logf, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), mainArgs+"="+strings.Join(append([]string{"--listen", "127.0.0.1:0", "--addr-file", addr, "--data", filepath.Join(dir, "data")}, args...), "\n"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); logf.Close() })
	var raw []byte
	for end := time.Now().Add(30 * time.Second); len(raw) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			logs, _ := os.ReadFile(logPath)
			t.Fatalf("no address in %s; the server's log:\n%s", addr, logs)
		}
		raw, _ = os.ReadFile(addr)
	}
	return strings.TrimSpace(string(raw)), logPath
}

// device is a phone's keystore: its statements to the store.
type device struct {
	id  string
	key ed25519.PrivateKey
	n   int
}

func newDevice() *device {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	return &device{id: keystore.DeviceIDFor(pub), key: key}
}

func (d *device) attest() string {
	d.n++
	nonce := licence.DeviceNonce(time.Now(), fmt.Sprintf("n%d", d.n))
	pub := base64.StdEncoding.EncodeToString(d.key.Public().(ed25519.PublicKey))
	a := ui.Attestation{DeviceID: d.id, DevicePub: pub, AppID: licence.StoreIdentity, Nonce: nonce, Boot: "green",
		Sig: base64.StdEncoding.EncodeToString(ed25519.Sign(d.key, keystore.AttestMsg(d.id, licence.StoreIdentity, nonce, "green")))}
	raw, _ := json.Marshal(a)
	return base64.StdEncoding.EncodeToString(raw)
}

// licences is a sync with headers h: the store's status.
func licences(t *testing.T, base string, h map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", base+"/v1/store/licences", nil)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// The store asks for the developer agreement its flags put in force, the
// transition counted from its first start with that version; without them
// it asks for none. A version with another text does not start.
func TestAgreementFlags(t *testing.T) {
	get := func(base string, out any) int {
		t.Helper()
		res, err := http.Get(base + "/v1/agreement")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_ = json.NewDecoder(res.Body).Decode(out)
		return res.StatusCode
	}
	base, _ := serve(t)
	if code := get(base, nil); code != 404 {
		t.Fatalf("without the flags: %d", code)
	}
	sum := strings.Repeat("ab", 32)
	flags := []string{"--agreement-id", "kario-store", "--agreement-version", "2", "--agreement-sha256", sum,
		"--agreement-url", "https://store.example/agreement/2", "--agreement-transition", "72h"}
	before := time.Now().UTC().Truncate(time.Second)
	base, _ = serve(t, flags...)
	var a struct{ ID, Version, SHA256, URL, Since, Due string }
	if code := get(base, &a); code != 200 || a.ID != "kario-store" || a.Version != "2" || a.SHA256 != sum || a.URL != "https://store.example/agreement/2" {
		t.Fatalf("with the flags: %d %+v", code, a)
	}
	since, err := time.Parse(time.RFC3339, a.Since)
	due, _ := time.Parse(time.RFC3339, a.Due)
	if err != nil || since.Before(before) || since.After(time.Now()) || due.Sub(since) != 72*time.Hour {
		t.Fatalf("in force since %s, due %s", a.Since, a.Due)
	}

	data := t.TempDir()
	run := func(agreement []string) *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), mainArgs+"="+strings.Join(append([]string{"--listen", "127.0.0.1:0", "--data", data}, agreement...), "\n"))
		return cmd
	}
	first := run(flags)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if raw, _ := os.ReadFile(filepath.Join(data, "state.json")); bytes.Contains(raw, []byte(sum)) {
			break
		}
		if time.Now().After(end) {
			_ = first.Process.Kill()
			t.Fatal("the agreement never reached the state")
		}
	}
	_ = first.Process.Kill()
	_ = first.Wait()
	changed := append([]string{}, flags...)
	changed[5] = strings.Repeat("cd", 32)
	out, err := run(changed).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "a changed text is a new version") {
		t.Fatalf("version 2 with another text: %v\n%s", err, out)
	}
}

// The account's name a request says (X-Kario-Account) gets nothing from
// the store by default, with a good statement of the phone or not: anyone
// can say any name.
func TestAccountNameAlone(t *testing.T) {
	base, _ := serve(t)
	if code := licences(t, base, map[string]string{licence.HeaderAccount: "alice@kario.test", licence.HeaderDevice: newDevice().attest()}); code != 401 {
		t.Fatalf("a sync by the account's name alone: %d", code)
	}
}
