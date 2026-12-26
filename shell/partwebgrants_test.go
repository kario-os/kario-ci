package shell

import (
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// A web page's permission is a grant of its own, the browser's
// "<app>/<scheme>:<host[:port]>": perm-set and perm-state name it with the
// chat server's port ({chat-port}), and a part that leaves one fails as it
// ends, as one that leaves a Wi-Fi network does (the selftest's map case
// allows the location once and takes it back). Before, a part's end
// looked at no grant.
func TestPartLeavesNoWebPagePermission(t *testing.T) {
	if !alone(t) {
		return
	}
	key := "com.phone.browser/http:127.0.0.1:{chat-port}"
	left := "#part a leaves web pages' permissions with com.phone.browser/http:127.0.0.1:8791 location granted"
	grant := "perm-set " + key + " location granted\nperm-state " + key + " location granted 1000\n"
	for _, s := range []struct {
		name, script, cases string
		leaks               bool
	}{
		{"left", "sleep 10\n#part a\n== grants\n" + grant + "#part b\n== b1\nsleep 10\n", "grants FAIL, b1 PASS", true},
		{"taken back", "sleep 10\n#part a\n== grants\n" + grant + "perm-set " + key + " location ask\nperm-state " + key + " location ask\n#part b\n== b1\nsleep 10\n",
			"grants PASS, b1 PASS", false},
		{"denied, at the end of a part on its own", "sleep 10\n#part a\n== denies\nperm-set " + key + " location denied\n", "denies FAIL", true},
	} {
		t.Run(s.name, func(t *testing.T) {
			var out strings.Builder
			c := snapCore(t)
			c.cfg.AppEnv = append(c.cfg.AppEnv, ui.EnvChatServer+"=http://127.0.0.1:8791")
			r := &Runner{C: c, Out: &out}
			ok := r.Run(s.script)
			if line := caseLine(r.Cases); line != s.cases || ok == s.leaks {
				t.Fatalf("cases %s (run passed %v)\n%s", line, ok, out.String())
			}
			if !s.leaks {
				return
			}
			want := left
			if strings.HasPrefix(s.name, "denied") {
				want = strings.TrimSuffix(left, "granted") + "denied"
			}
			for _, c := range r.Cases {
				if c.Status == "FAIL" && !strings.Contains(c.Message, want) {
					t.Errorf("the failure says %q, not %q", c.Message, want)
				}
			}
		})
	}
}

// perm-grant: a case that needs an app's permission granted has it. One to
// be asked is asked again after the case, a denied one denied again, failed
// or not; one granted before (an earlier case's answer) stays granted, and
// an answer the case gave itself stays.
func TestPermGrantStep(t *testing.T) {
	if !alone(t) {
		return
	}
	const app = "com.phone.weather "
	state := func(perm, want string) string { return "perm-state " + app + perm + " " + want + " 100\n" }
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	r.Run("== asks\nperm-grant " + app + "location\n" + state("location", "granted") +
		"== after it\n" + state("location", "ask") + "perm-set " + app + "location granted\nperm-set " + app + "camera denied\n" +
		"== granted before\nperm-grant " + app + "location\n" +
		"== still granted\n" + state("location", "granted") + "perm-set " + app + "location ask\n" +
		"== answered in the case\nperm-grant " + app + "camera\nperm-set " + app + "camera ask\n" +
		"== keeps the answer\n" + state("camera", "ask") + "perm-set " + app + "camera denied\n" +
		"== denied before, fails\nperm-grant " + app + "camera\n" + state("camera", "granted") + "wait not-on-the-screen 50\n")
	want := "asks PASS, after it PASS, granted before PASS, still granted PASS, answered in the case PASS, keeps the answer PASS, denied before, fails FAIL"
	if got := caseLine(r.Cases); got != want {
		t.Fatalf("cases %s, want %s\n%s", got, want, out.String())
	}
	r = &Runner{C: r.C, Out: &out}
	if !r.Run("== after that\n" + state("camera", "denied") + "perm-set " + app + "camera ask\n") {
		t.Fatalf("after the failed case:\n%s", out.String())
	}
	if n := strings.Count(out.String(), "perm-grant: "); n != 6 {
		t.Errorf("%d perm-grant lines, want 6 (granted and put back in three cases, not in granted before):\n%s", n, out.String())
	}
}
