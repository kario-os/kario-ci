package shell

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/audio"
	"github.com/kario-os/kario/audio/route"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// A part ends with the phone as a fresh boot left it: in one Shell (a
// serial make selftest, the baselines recorded) the parts after it see
// what it leaves, on a stack of its own (--parallel) none does. Night pass
// 209: the metered Wi-Fi case ended #part update on Kario-Office, and every
// later part's status bar showed Wi-Fi. What a part leaves fails its last case
// that ran, naming the item and both values; a part that puts back what it
// changed passes, and one does not answer for what the part before it left.
func TestPartEndsAsTheBootLeftIt(t *testing.T) {
	if !alone(t) {
		return
	}
	const (
		join    = "wifi-join Kario-Office kario1234\n"
		station = "#part a leaves Wi-Fi: on Kario-Office (a fresh boot: on no network)"
		known   = "#part a leaves known Wi-Fi networks with Kario-Office (unlike a fresh boot)"
	)
	for _, s := range []struct {
		name, script, only, cases string
		leaks                     []string
	}{
		{"joined", "sleep 10\n#part a\n== joins\n" + join + "#part b\n== b1\nsleep 10\n", "",
			"joins FAIL, b1 PASS", []string{station, known}},
		{"joined, the part's last case skipped", "sleep 10\n#part a\n== joins\n" + join + "== later\nrequire-env KARIO_TEST_NEVER_SET\nkey f4\n#part b\n== b1\nsleep 10\n", "",
			"joins FAIL, later SKIP, b1 PASS", []string{station, known}},
		{"forgotten again", "sleep 10\n#part a\n== joins\n" + join + "wifi-forget Kario-Office\n#part b\n== b1\nsleep 10\n", "",
			"joins PASS, b1 PASS", nil},
		{"at the end of a part on its own", "sleep 10\n#part a\n== joins\n" + join, "",
			"joins FAIL", []string{station, known}},
		{"with --only", "sleep 10\n#part a\n== joins\n" + join + "== forgets\nwifi-forget Kario-Office\n#part b\n== b1\nsleep 10\n", "joins|b1",
			"joins PASS, forgets SKIP, b1 PASS", nil},
		{"the clock kept for the part's next case", "sleep 10\n#part a\n== moves\ntimeshift 60\n# clock kept for: back\n#part b\n== b1\nsleep 10\n#part a\n== back\nclock-reset\n", "",
			"moves PASS, b1 PASS, back PASS", nil},
		{"the clock left moved", "sleep 10\n#part a\n== moves\ntimeshift 60\n#part b\n== b1\nsleep 10\n", "",
			"moves FAIL, b1 PASS", []string{"#part a leaves clock: 1m0s ahead (a fresh boot: the machine's)"}},
	} {
		t.Run(s.name, func(t *testing.T) {
			var out strings.Builder
			r := &Runner{C: snapCore(t), Out: &out}
			if s.only != "" {
				r.Only = regexp.MustCompile(s.only)
			}
			ok := r.Run(s.script)
			if line := caseLine(r.Cases); line != s.cases || ok != (s.leaks == nil) {
				t.Fatalf("cases %s (run passed %v)\n%s", line, ok, out.String())
			}
			var msg string
			for _, c := range r.Cases {
				if c.Status == "FAIL" {
					msg = c.Message
				}
			}
			for _, l := range s.leaks {
				if !strings.HasPrefix(msg, "ends its part unlike a fresh boot: ") || !strings.Contains(msg, l) {
					t.Errorf("the failure says %q, not %q", msg, l)
				}
			}
			if s.only != "" && !strings.Contains(out.String(), station) {
				t.Errorf("with --only the leak is not reported:\n%s", out.String())
			}
		})
	}
}

// e2eNoStoreEnv has a child of the test binary run #part store on a stack
// whose Shell hands apps no store backend (TestStorePartWithoutAStore).
const e2eNoStoreEnv = "KARIO_E2E_NO_STORE"

// #part store where the Shell hands apps no store backend: the backend's
// case is skipped (require-store) and the part still ends as a fresh boot
// left it. Before, that case uninstalled the notes app the cases above it
// had left installed, and the part's last case failed: the pixel
// selftest's #part store, 2026-12-13, its Shell having read
// phone-storesrv's address file before the address was in it.
func TestStorePartWithoutAStore(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eNoStoreEnv) != "" {
		storePartWithoutAStore(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eNoStoreEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

func storePartWithoutAStore(t *testing.T) {
	t.Setenv(ui.EnvStoreServer, "")
	c, svcs := e2eStackWith(t, func(_ string, cfg *Config) {
		cfg.AppEnv = slices.DeleteFunc(cfg.AppEnv, func(kv string) bool { return strings.HasPrefix(kv, ui.EnvStoreServer+"=") })
	})
	script, err := SelectParts(SelftestScript, []string{"store"})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: c, Out: &out, Scale: raceScale, KillService: svcs.kill}
	if !r.Run(script) {
		t.Fatalf("#part store without a store backend:\n%s", out.String())
	}
	if !slices.ContainsFunc(r.Cases, func(k CaseResult) bool { return k.Status == "SKIP" && strings.HasPrefix(k.Message, "needs store") }) {
		t.Fatalf("no case skipped for want of the store backend:\n%s", out.String())
	}
	t.Log("\n" + out.String())
}

// A banner still up as a part ends is on the next part's first snapshot,
// though its notification is gone (a serial run: ota off took the
// update's notification away, and the calendar's month view showed its
// banner). One that goes by itself, as a notification's does in 4 s, is
// waited out past the grace; one that stays is left.
func TestPartLeavesNoBannerUp(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	for _, s := range []struct {
		up    time.Duration
		leaks bool
	}{{time.Minute, true}, {4 * time.Second, false}} {
		r := &Runner{C: c, Out: &strings.Builder{}}
		r.bootState = r.partState()
		r.enterPart("update")
		c.banner = &banner{title: "System · System update installed", until: time.Now().Add(s.up)}
		leaks := strings.Join(r.partLeaks(false), "\n")
		want := "#part update leaves the banner: System · System update installed (a fresh boot: none)"
		if s.leaks && leaks != want || !s.leaks && leaks != "" {
			t.Errorf("a banner up for %v leaves %q", s.up, leaks)
		}
		c.banner = nil
	}
}

// A volume key in a call keeps the call volume for that output, also
// where it ends at the default (the VoIP call's case steps down and up
// again): a call volume at the default is as a fresh boot's, one
// elsewhere is left. Before, the case at the default failed #part chat.
func TestPartCallVolumeAtTheDefault(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	for _, s := range []struct {
		v    float64
		want string
	}{
		{audio.DefaultVolume(audio.Call), ""},
		{0.5, "#part chat leaves setting call_volumes.speaker: 0.5 (a fresh boot: none)"},
	} {
		r := &Runner{C: c, Out: &strings.Builder{}}
		r.bootState = r.partState()
		r.enterPart("chat")
		c.settings.CallVolumes = map[string]float64{route.Speaker: s.v}
		if leaks := strings.Join(r.partLeaks(false), "\n"); leaks != s.want {
			t.Errorf("the speaker's call volume at %v leaves %q, want %q", s.v, leaks, s.want)
		}
		c.settings.CallVolumes = nil
	}
}

// A case outside #part phone that adds a call to telephonyd's log fails
// its part, named: the log cannot be cleaned on the phone, and the parts'
// recent calls differ whether they run in one Shell or each on its own
// (night pass 219: the case of a call while a message is sending, at the
// end of #part sms, put its caller under 47-sim-pin's dialog). The phone
// part's own calls are its, as are svccrash's (callParts); a comment in
// the case does not excuse a call (the ten "# calls kept:" cases of
// 2026-12-03 moved to #part phone).
func TestPartCallsStayInThePhonePart(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var mu sync.Mutex
	var calls []ui.TelLogEntry
	if _, err := wire.ServeHub(filepath.Join(c.cfg.RunDir, svc.TelephonydSock), func(method string, params json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if method == svc.TelSimRing {
			var p struct{ Number string }
			_ = json.Unmarshal(params, &p)
			calls = append(calls, ui.TelLogEntry{Number: p.Number, Dir: "in", Result: "answered", At: int64(len(calls))})
		}
		return calls, nil
	}); err != nil {
		t.Fatal(err)
	}
	c.tel = &telStatus{}
	const want = `#part sms adds calls to telephonyd's log, which cannot be cleaned on the phone: "a call while sending" (13800000002)`
	for _, s := range []struct {
		part, comment, cases string
	}{
		{"sms", "", "a call while sending PASS, quiet FAIL, b1 PASS"},
		{"phone", "", "a call while sending PASS, quiet PASS, b1 PASS"},
		{"svccrash", "", "a call while sending PASS, quiet PASS, b1 PASS"},
		{"sms", "# calls kept: a call while sending\n", "a call while sending PASS, quiet FAIL, b1 PASS"},
	} {
		var out strings.Builder
		r := &Runner{C: c, Out: &out}
		r.Run("sleep 10\n#part " + s.part + "\n== a call while sending\n" + s.comment + "tel ring 13800000002\n== quiet\nsleep 10\n#part b\n== b1\nsleep 10\n")
		var msg string
		for _, k := range r.Cases {
			if k.Status == "FAIL" {
				msg = k.Message
			}
		}
		if line := caseLine(r.Cases); line != s.cases || strings.HasSuffix(s.cases, "quiet FAIL, b1 PASS") && !strings.Contains(msg, want) {
			t.Errorf("#part %s with %q: cases %s, the failure says %q\n%s", s.part, s.comment, line, msg, out.String())
		}
	}
}
