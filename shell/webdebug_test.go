package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/sandbox"
)

// PHONE_WEBVIEW_DEBUG's words: the sandbox's layers left out, core dumps,
// variables for WebKit and Mesa, phone-webview's own words handed on; the
// web process's own environment is not a debug run's to change.
func TestParseWebDebug(t *testing.T) {
	d := parseWebDebug("core,noseccomp nolandlock,nons,nouid,crash,gl-hw,fake-audiod,handover-copy,MESA_DEBUG=1,JSC_useJIT=false,HOME=/tmp,1x=1,bogus")
	if !d.core || !d.noNS || !d.noUID {
		t.Errorf("core %v, nons %v, nouid %v", d.core, d.noNS, d.noUID)
	}
	if !slices.Equal(d.skip, []string{sandbox.SkipSeccomp, sandbox.SkipLandlock}) {
		t.Errorf("skip %q", d.skip)
	}
	if want := []string{"MESA_DEBUG=1", "JSC_useJIT=false", webDebugEnv + "=crash,gl-hw,fake-audiod,handover-copy"}; !slices.Equal(d.env, want) {
		t.Errorf("env %q, want %q", d.env, want)
	}
	if want := []string{"HOME=/tmp", "1x=1", "bogus"}; !slices.Equal(d.unknown, want) {
		t.Errorf("not understood %q, want %q", d.unknown, want)
	}
	what := d.what("/data/web/a")
	for _, want := range []string{"core dumps into /data/web/a", "sandbox without seccomp, landlock, namespaces, uid", "not understood: HOME=/tmp 1x=1 bogus"} {
		if !strings.Contains(what, want) {
			t.Errorf("%q lacks %q", what, want)
		}
	}
	if d := parseWebDebug(""); len(d.words) != 0 || d.core || len(d.skip) != 0 || len(d.env) != 0 {
		t.Errorf("no debug run: %+v", d)
	}
}

// The words phone-webview reads itself (debug_word in webview/*.c) are
// the ones the Shell hands it: any other is not understood and dropped.
func TestWebDebugOwnAreThoseOfPhoneWebview(t *testing.T) {
	files, err := filepath.Glob("../webview/*.c")
	if err != nil || len(files) == 0 {
		t.Fatalf("phone-webview's sources: %v %v", files, err)
	}
	word := regexp.MustCompile(`debug_word\("([^"]+)"\)`)
	var read []string
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range word.FindAllSubmatch(src, -1) {
			read = append(read, string(m[1]))
		}
	}
	slices.Sort(read)
	if read = slices.Compact(read); !slices.Equal(read, slices.Sorted(slices.Values(webDebugOwn))) {
		t.Errorf("phone-webview reads %q, the Shell hands it %q", read, webDebugOwn)
	}
}

// A debug run's core dumps and layers left out reach the launcher's
// policy; without one the policy has neither.
func TestWebDebugPolicy(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "phone-sandbox"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Core{}
	c.cfg.AppBinDir = bin
	a := &App{M: &Manifest{ID: "com.test.web"}}
	policy := func(dbg webDebug) sandbox.Policy {
		cmd, err := c.webCommand(a, "/usr/lib/phone/bin/phone-webview", t.TempDir(), nil, false, webDecoder{}, dbg)
		if err != nil {
			t.Fatal(err)
		}
		var p sandbox.Policy
		if err := json.Unmarshal([]byte(cmd.Args[1]), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := policy(parseWebDebug("")); p.Core || len(p.Skip) != 0 {
		t.Errorf("no debug run: core %v, skip %q", p.Core, p.Skip)
	}
	if p := policy(parseWebDebug("core,noseccomp")); !p.Core || !slices.Equal(p.Skip, []string{sandbox.SkipSeccomp}) {
		t.Errorf("core,noseccomp: core %v, skip %q", p.Core, p.Skip)
	}
}

// PHONE_WEBVIEW_GPU: 0 keeps pages on the CPU whatever the SKU says, soft
// asks phone-webview for the GPU path on the software rasterizer.
func TestWebGPUEnv(t *testing.T) {
	c := &Core{}
	c.cfg.SKU.WebGPU = true
	t.Setenv(webGPUEnv, "0")
	if c.webGPU() {
		t.Error("PHONE_WEBVIEW_GPU=0: pages on the GPU")
	}
	t.Setenv(webGPUEnv, "soft")
	if args := strings.Join(c.webArgs(nil, true), " "); !strings.HasSuffix(args, "--gpu --soft-gl") {
		t.Errorf("PHONE_WEBVIEW_GPU=soft: %q", args)
	}
	t.Setenv(webGPUEnv, "")
	if args := strings.Join(c.webArgs(nil, true), " "); strings.Contains(args, "--soft-gl") {
		t.Errorf("the SKU's GPU: %q", args)
	}
}

// The kernel's lines about WebKit's processes and Landlock's denials, the
// last ones only.
func TestWebKernelLines(t *testing.T) {
	log := strings.Join([]string{
		"[  10.0] usb 1-1: new device",
		"[  20.0] WPEWebProcess[812]: unhandled exception: SIGILL in libWPEWebKit-2.0.so.1.9.10[ffff8000+4000000]",
		"[  21.0] Memory cgroup out of memory: Killed process 900 (WPEWebProcess) total-vm:1000kB",
		"[  22.0] audit: type=1423 landlock: domain=1 blockers=fs.read_file path=\"/dev/dri\" denied",
		"[  23.0] WPENetworkProce/901: potentially unexpected fatal signal 6.",
	}, "\n")
	got := webKernelLines(log, 3)
	if len(got) != 3 || !strings.Contains(got[0], "Killed process 900") || !strings.Contains(got[1], "landlock") || !strings.Contains(got[2], "signal 6") {
		t.Fatalf("got %q", got)
	}
	if got := webKernelLines("[ 1.0] nothing\n", 6); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

// A page's prompt() field is said by the page's question, or by the
// screen's title for a question without words: the audit the selftest runs
// on the image's WebKit found it said as nothing.
func TestWebPromptIsSaid(t *testing.T) {
	c := loopCore(t, t.TempDir())
	srv, cli, err := sidePair()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	defer cli.Close()
	if err := c.onLoop(func() error {
		c.booted = time.Now().Add(-bootDuration)
		a := webPage(c, "https://example.com")
		key := a.M.ID + "/page/web"
		p := &webProc{app: a, ctl: srv}
		wv := &webView{proc: p, id: 1, key: key, src: "https://example.com"}
		c.webviews[key] = wv
		defer delete(c.webviews, key)
		for message, want := range map[string]string{"Name this page": "Name this page", "": tr.T("The page asks"), "?": tr.T("The page asks")} {
			c.webPrompt(wv, webMsg{ID: 1, Kind: "prompt", Message: message})
			v := c.sys.top()
			if v == nil || v.S.ID != "sys.prompt" {
				return fmt.Errorf("no prompt for %q", message)
			}
			if got := c.speakNode(v, &v.S.Body[2]).label; got != want {
				t.Errorf("the field of %q is said %q, want %q", message, got, want)
			}
			if problems := c.a11yProblems(); len(problems) != 0 {
				t.Errorf("the prompt %q: %q", message, problems)
			}
			c.endPrompt(false, "")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// What a crashed page shows in its place is in the Shell's log, once while
// it stays (the device test reads it there, as a tester can), with what the
// kernel knows of it.
func TestWebCrashLogsWhy(t *testing.T) {
	replaceHook(t, &kernelLog, func() string { return "[ 5.0] WPEWebProcess/31: potentially unexpected fatal signal 11.\n" })
	c := loopCore(t, t.TempDir())
	var logged bytes.Buffer
	_ = c.onLoop(func() error {
		c.log = log.New(&logged, "", 0)
		a := webPage(c, "https://bing.com")
		key := a.M.ID + "/page/web"
		p := &webProc{app: a}
		c.webviews[key] = &webView{proc: p, id: 1, key: key, src: "https://bing.com"}
		defer delete(c.webviews, key)
		const why = "This page crashed repeatedly: Reloading stopped."
		for range 2 {
			c.webMessage(p, webMsg{T: "state", View: 1, URL: "https://bing.com/", Error: why, Crashed: true}, nil)
		}
		if n := strings.Count(logged.String(), "web view "+key+": its web process ended; in place of the page: "+why); n != 1 {
			t.Errorf("logged %d times:\n%s", n, logged.String())
		}
		if !strings.Contains(logged.String(), "kernel: [ 5.0] WPEWebProcess/31: potentially unexpected fatal signal 11.") {
			t.Errorf("no kernel line:\n%s", logged.String())
		}
		return nil
	})
}
