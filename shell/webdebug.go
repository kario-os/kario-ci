package shell

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/kario-os/kario/sandbox"
)

// webDebugEnv asks the web processes for a debug run (17-app-sandbox.md
// §2.1, 47-6t-checklist-part1.md §14.29): set in the Shell's own environment, by
// root only (a test boot's systemd.setenv=, systemctl set-environment on a
// phone), never by default. Its words, separated by commas or spaces:
//
//	core        the web processes may dump core, into the app's web data directory
//	noseccomp   seccomp left out
//	nolandlock  Landlock left out
//	nons        no namespaces of their own
//	nouid       the Shell's uid (root) instead of the app's web uid
//	crash       a page whose address has kario-debug-crash ends its web process as a crash does
//	cancel      a page whose address has kario-debug-cancel fails as cancelled once (-all: always)
//	gl-hw       Mesa tries the hardware (and Zink) before its software rasterizer
//	gpu-paint   WebKit paints with GL (Skia's GPU path), not on the CPU
//	fake-audiod a fake phone-audiod takes the pages' sound and logs what it heard
//	handover-copy frames handed over in their buffers even where a CPU mapping of
//	            them does not show the GPU's pixels (QEMU's virgl), and copied too
//	NAME=value  in the web processes' environment (MESA_DEBUG=1, JSC_useJIT=false …)
const webDebugEnv = "PHONE_WEBVIEW_DEBUG"

// webDebug is a parsed webDebugEnv.
type webDebug struct {
	words             []string
	core, noNS, noUID bool
	skip              []string
	env               []string // NAME=value words, then phone-webview's own words
	unknown           []string
}

// webDebugOwn are the words phone-webview reads itself (webview/phone-webview.c).
var webDebugOwn = []string{"crash", "cancel", "gl-hw", "gpu-paint", "fake-audiod", "handover-copy"}

var webDebugName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func parseWebDebug(s string) webDebug {
	var d webDebug
	var own []string
	kept := webEnvNames()
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		d.words = append(d.words, w)
		name, _, isEnv := strings.Cut(w, "=")
		switch {
		case w == "core":
			d.core = true
		case w == "noseccomp":
			d.skip = append(d.skip, sandbox.SkipSeccomp)
		case w == "nolandlock":
			d.skip = append(d.skip, sandbox.SkipLandlock)
		case w == "nons":
			d.noNS = true
		case w == "nouid":
			d.noUID = true
		case slices.Contains(webDebugOwn, w):
			own = append(own, w)
		case isEnv && webDebugName.MatchString(name) && !slices.Contains(kept, name):
			d.env = append(d.env, w)
		default:
			d.unknown = append(d.unknown, w)
		}
	}
	if len(own) > 0 {
		d.env = append(d.env, webDebugEnv+"="+strings.Join(own, ","))
	}
	return d
}

// webEnvNames are the variables webEnv sets, which a debug run keeps.
func webEnvNames() []string {
	var names []string
	for _, kv := range webEnv("", "", "") {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	return append(names, webDebugEnv, sandbox.Env)
}

// webEndFacts is what the kernel knows of a web process that ended, for
// the Shell's log (47-6t-checklist-part1.md §14.29: report 017's crashes left no
// core and no reason): the tree's group (its memory against its limit and
// the OOM kills, its tasks against pids.max and the forks refused) and the
// kernel's last lines naming WebKit's processes or a Landlock denial (a
// fatal signal, an OOM kill, an audit record).
func (c *Core) webEndFacts(a *App) string {
	var parts []string
	if c.cg != nil {
		id := webGroup(a)
		ooms, kills := c.cg.memEvents(id)
		parts = append(parts, fmt.Sprintf("memory peak %s of %s, oom %d, oom_kill %d; tasks peak %s of %s, forks refused %d",
			cgMB(c.cg.value(id, "memory.peak")), cgMB(c.cg.value(id, "memory.max")), ooms, kills,
			strings.TrimSpace(c.cg.value(id, "pids.peak")), strings.TrimSpace(c.cg.value(id, "pids.max")), cgKey(c.cg.value(id, "pids.events"), "max")))
	}
	if lines := webKernelLines(kernelLog(), 6); len(lines) > 0 {
		parts = append(parts, "kernel: "+strings.Join(lines, " | "))
	}
	return strings.Join(parts, "; ")
}

func cgMB(v string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return strings.TrimSpace(v)
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// kernelLog is the kernel's ring buffer (root only), "" where it cannot be read.
var kernelLog = func() string {
	n, err := unix.Klogctl(unix.SYSLOG_ACTION_SIZE_BUFFER, nil)
	if err != nil || n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	if n, err = unix.Klogctl(unix.SYSLOG_ACTION_READ_ALL, buf); err != nil {
		return ""
	}
	return string(buf[:n])
}

// webKernelLines are the last n lines of the kernel's log about WebKit's
// processes (their names cut to the kernel's 15 bytes) or a Landlock denial.
func webKernelLines(log string, n int) []string {
	var out []string
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "WPEWebProcess") || strings.Contains(l, "WPENetworkProce") || strings.Contains(l, "phone-webview") ||
			strings.Contains(l, "landlock") && strings.Contains(l, "denied") {
			out = append(out, strings.TrimSpace(l))
		}
	}
	return out[max(0, len(out)-n):]
}

// what says what a debug run changes, for the Shell's log.
func (d webDebug) what(data string) string {
	var parts []string
	if d.core {
		parts = append(parts, "core dumps into "+data)
	}
	var out []string
	out = append(out, d.skip...)
	if d.noNS {
		out = append(out, "namespaces")
	}
	if d.noUID {
		out = append(out, "uid")
	}
	if len(out) > 0 {
		parts = append(parts, "sandbox without "+strings.Join(out, ", "))
	}
	if len(d.env) > 0 {
		parts = append(parts, "environment "+strings.Join(d.env, " "))
	}
	if len(d.unknown) > 0 {
		parts = append(parts, "not understood: "+strings.Join(d.unknown, " "))
	}
	if len(parts) == 0 {
		return "nothing changed"
	}
	return strings.Join(parts, "; ")
}
