package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/devctl"
)

const (
	devFuzzApp   = "com.example.devfuzz"
	devFuzzLines = 16
	// devFuzzAnswer bounds each request's answer and the connection's
	// end once the computer's side is closed, past what injected keys
	// take by design.
	devFuzzAnswer = 10 * time.Second
)

// devFuzzRig is what every input shares in one process: the services'
// stand-ins and the system app fuzz.app of newAppFuzzRig (the computer's
// requests must not touch a system app), and an app the computer
// installs, signed by a development store.
type devFuzzRig struct {
	*appFuzzRig
	pkg []byte
	key string
}

// devFuzzBody: the operation's request is followed by Size bytes.
func devFuzzBody(op string) bool {
	return op == devctl.OpInstall || op == devctl.OpPush || op == devctl.OpUpdate
}

// line is the request line, and the bytes sent after it, that a line of
// the input stands for: one starting with { as it is; else its first
// byte picks the operation and the rest is the request's JSON object or
// the operation's one argument (the app, path, key, text, keys, unit,
// port or target). After a tab comes the body, its size the request's
// unless that says one. @app stands for the installed app's id, @key for
// the development store's root, a body of @pkg for the app's package.
func (rig *devFuzzRig) line(l []byte) (req, body []byte) {
	s := strings.NewReplacer("@app", devFuzzApp, "@key", rig.key).Replace(string(l))
	head, tail, _ := strings.Cut(s, "\t")
	body = []byte(tail)
	if tail == "@pkg" {
		body = rig.pkg
	}
	if head == "" || head[0] == '{' {
		return []byte(head), body
	}
	op, rest := devctl.Ops[int(head[0])%len(devctl.Ops)], head[1:]
	var m map[string]any
	if json.Unmarshal([]byte(rest), &m) != nil || m == nil {
		m = map[string]any{}
		switch op {
		case devctl.OpTrust:
			m["key"] = rest
		case devctl.OpLogs, devctl.OpReload, devctl.OpRestart, devctl.OpUninstall, devctl.OpDebug:
			m["app"] = rest
		case devctl.OpPush, devctl.OpPull:
			m["path"] = rest
		case devctl.OpKey:
			m["keys"] = strings.Fields(rest)
		case devctl.OpType:
			m["text"] = rest
		case devctl.OpSyslog:
			m["unit"] = rest
		case devctl.OpForward:
			m["port"], _ = strconv.Atoi(rest)
		case devctl.OpReboot:
			m["target"] = rest
		}
	}
	m["op"] = op
	if _, ok := m["size"]; !ok && devFuzzBody(op) {
		m["size"] = len(body)
	}
	req, _ = json.Marshal(m)
	return req, body
}

func newDevFuzzRig(f *testing.F) *devFuzzRig {
	rig := &devFuzzRig{appFuzzRig: newAppFuzzRig(f)}
	rig.pkg, rig.key = devPackage(f, filepath.Join(f.TempDir(), "devstore"), map[string]string{
		"manifest.json": `{"id": "` + devFuzzApp + `", "name": "Dev fuzz", "exec": "app", "version": "1.0"}`,
		"app":           "#!/bin/sh\nexec cat <&3 >/dev/null\n",
	}, "app")
	return rig
}

// FuzzDevLink is what the trusted computer writes on the developer link
// (RunDir/dev.sock, 29-app-development.md §3): each line a request on a
// connection of its own, decoded by devctl as the Shell decodes it and
// dispatched to its operation with developer mode on, the computer on the
// simulated cable trusted (its firewall letting SSH through, as developer
// mode has it), and an app installed in developer mode from a development
// store the phone trusts. A restart has a stand-in; on the developer
// machine the Shell refuses system updates (no RAUC) and screenshots (no
// renderer) itself. Every request gets an answer, an OK or a refusal with
// its reason, an OK only for what devctl's checks take; what follows it is
// what the operation sends (Size bytes, a further answer after a body, a
// log, nothing); the Shell ends the connection in its time once the
// computer's side is closed; its loop keeps coming round; no panic.
func FuzzDevLink(f *testing.F) {
	rig := newDevFuzzRig(f)
	op := func(o string) string { // a letter that picks o, never a newline
		for i, x := range devctl.Ops {
			if x == o {
				for i < 'A' {
					i += len(devctl.Ops)
				}
				return string(rune(i))
			}
		}
		panic(o)
	}
	seed := func(lines ...string) { f.Add([]byte(strings.Join(lines, "\n"))) }
	seed(op(devctl.OpLogs)+"@app", op(devctl.OpReload)+"@app", op(devctl.OpRestart)+"@app", op(devctl.OpLogs)+`{"app":"@app","follow":true}`,
		op(devctl.OpUninstall)+"@app", op(devctl.OpInstall)+"\t@pkg", op(devctl.OpLogs)+"@app")
	seed(op(devctl.OpPush)+"notes/a.txt\thello", op(devctl.OpPull)+"notes/a.txt", op(devctl.OpPush)+"@app:files/b\tdata",
		op(devctl.OpPull)+"@app:files/b", op(devctl.OpPush)+`{"path":"c","size":9,"mode":493}`+"\tshort", op(devctl.OpPull)+"../x",
		op(devctl.OpPull)+"/etc/passwd", op(devctl.OpPush)+"fuzz.app:x\ty", op(devctl.OpPull)+"notes")
	seed(op(devctl.OpTrust)+"@key", op(devctl.OpTrust)+"AAAA", op(devctl.OpKey)+"down shift+up enter esc", op(devctl.OpKey)+"nope",
		op(devctl.OpType)+"hi\u00e9", op(devctl.OpSyslog)+"", op(devctl.OpSyslog)+`{"unit":"shell","lines":3,"follow":true}`,
		op(devctl.OpForward)+"8080", op(devctl.OpForward)+`{"port":80,"reverse":true}`)
	seed(op(devctl.OpReboot)+"bootloader", op(devctl.OpReboot)+"x", op(devctl.OpScreenshot), op(devctl.OpBugreport),
		op(devctl.OpUpdate)+"\tnot a bundle", op(devctl.OpDebug)+`{"app":"@app","attach":true}`, op(devctl.OpRestart)+"fuzz.app")
	seed(`{"op":"install","size":99999999999}`, `{"op":"install","size":-1}`, `{"op":"logs","app":"fuzz.app"}`, `{not json`, ``,
		`{"op":"nope"}`, `{"op":"push","path":"x","size":5}`+"\t12345", `{"op":"install","size":5}`+"\t12")
	f.Fuzz(func(t *testing.T, data []byte) {
		rig.input(t, data)
	})
}

func (rig *devFuzzRig) input(t *testing.T, data []byte) {
	c, err := New(Config{W: 40, H: 24, AppsDir: rig.apps, AppBinDir: t.TempDir(), RunDir: rig.run, StateDir: t.TempDir(),
		Log: testLog(t), FreezeAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	// What a Shell's Shutdown leaves open, once its loop is gone.
	t.Cleanup(func() {
		rig.hangUp()
		if c.dev.ln != nil {
			c.dev.ln.Close()
		}
		close(c.nfc.out)
		close(c.display.out)
	})
	runLoop(t, c)
	err = c.onLoopThen(func(done func(error)) {
		c.settings.DeveloperMode, c.usb.trusted, c.usb.simOn = true, true, true
		c.usb.link.TCP = []uint16{22}
		c.dev.reboot = func(string) error { return nil }
		c.update.rauc = "no-such-rauc"
		if _, err := c.devTrust(rig.key); err != nil {
			done(err)
			return
		}
		c.devInstall(rig.pkg, func(_ string, err error) { done(err) })
	})
	if err != nil {
		t.Fatal(err)
	}
	run := &appFuzzRun{t: t, c: c}
	for i, l := range bytes.Split(data, []byte("\n")) {
		if i == devFuzzLines {
			break
		}
		req, body := rig.line(bytes.TrimSuffix(l, []byte("\r")))
		devFuzzRequest(t, c, req, body)
		run.on("a request", func() {})
	}
	run.on("the end", func() {
		if a := c.appByID(appFuzzID); a == nil || a.M.installed {
			t.Errorf("the system app %s is gone or taken for an installed one", appFuzzID)
		}
	})
}

// devFuzzRequest writes one request, and its body once the Shell takes
// it, and reads what the Shell answers until it ends the connection.
func devFuzzRequest(t *testing.T, c *Core, line, body []byte) {
	t.Helper()
	req, refused := devctl.ReadRequest(bufio.NewReader(bytes.NewReader(append(bytes.Clone(line), '\n'))))
	budget := devFuzzAnswer + time.Duration(len(req.Keys))*(devKeyGap+overlayArmDelay) +
		time.Duration(utf8.RuneCountInString(req.Text))*(devTypeGap+overlayArmDelay)
	nc, err := net.Dial("unix", c.DevLinkPath())
	if err != nil {
		t.Fatal(err)
	}
	conn := nc.(*net.UnixConn)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(budget))
	if _, err := conn.Write(append(bytes.Clone(line), '\n')); err != nil {
		t.Fatalf("%s: writing the request: %v", line, err)
	}
	r := bufio.NewReader(conn)
	answer := func(what string) devctl.Reply {
		raw, err := r.ReadBytes('\n')
		var rep devctl.Reply
		switch {
		case errors.Is(err, os.ErrDeadlineExceeded):
			t.Fatalf("%s: no %s within %v", line, what, budget)
		case err != nil:
			t.Fatalf("%s: no %s: %v (%q)", line, what, err, raw)
		case json.Unmarshal(raw, &rep) != nil:
			t.Fatalf("%s: the %s is not a reply: %q", line, what, raw)
		case !rep.OK && rep.Error == "":
			t.Fatalf("%s: a refusal without its reason: %q", line, raw)
		}
		return rep
	}
	body = body[:min(len(body), int(max(req.Size, 0)))]
	ok := devFuzzBody(req.Op) && refused == nil
	if !ok {
		_ = conn.CloseWrite()
	}
	rep := answer("answer")
	if refused != nil && rep.OK {
		t.Fatalf("%s: devctl refuses it (%v), the Shell answered OK", line, refused)
	}
	if ok && rep.OK {
		go func() {
			_, _ = conn.Write(body)
			_ = conn.CloseWrite()
		}()
		for rep = answer("answer after the body"); rep.OK && rep.More; rep = answer("answer after its progress") {
		}
	} else if ok {
		_ = conn.CloseWrite()
	}
	rest, err := io.ReadAll(r)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("%s: the connection did not end within %v", line, budget)
	}
	switch op := req.Op; {
	case !rep.OK || refused != nil:
		if len(rest) > 0 {
			t.Fatalf("%s: %q after the refusal", line, rest)
		}
	case devctl.Binary(op):
		if int64(len(rest)) != rep.Size {
			t.Fatalf("%s: %d bytes after an answer of %d", line, len(rest), rep.Size)
		}
	case op == devctl.OpLogs || op == devctl.OpSyslog || op == devctl.OpDebug || op == devctl.OpForward:
	default:
		if len(rest) > 0 {
			t.Fatalf("%s: %q after the answer", line, rest)
		}
	}
}
