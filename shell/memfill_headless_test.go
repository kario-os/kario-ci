package shell

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// memFillCore is a Shell with three apps running in a delegated group made
// of files, as mem-fill and mem-press read it.
func memFillCore(t *testing.T) (*Core, string) {
	t.Helper()
	shorten(t, &memSettleIn, 50*time.Millisecond)
	c := snapCore(t)
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "shell"), 0o755); err != nil {
		t.Fatal(err)
	}
	events := "low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\noom_group_kill 0\n"
	for name, v := range map[string]string{"memory.max": "max\n", "memory.high": "max\n", "memory.current": "1048576\n",
		"memory.events": events, "shell/memory.events": events,
		"memory.pressure": "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c.cg = &cgroups{base: base, feat: cgFeatures{Memory: true, MemoryHigh: true}}
	for _, id := range []string{"com.test.frozen", "com.test.bg", "com.test.fg"} {
		c.apps = append(c.apps, &App{M: &Manifest{ID: id, Name: id}, running: true})
	}
	return c, base
}

// setKey sets one value of a flat-keyed group file.
func setKey(path, key string, v int64) {
	lines := strings.Split(cgRead(path), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, key+" ") {
			lines[i] = key + " " + strconv.FormatInt(v, 10)
		}
	}
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// postSoon posts f to the loop in a moment.
func postSoon(c *Core, f func()) { time.AfterFunc(2*time.Millisecond, func() { c.Post(f) }) }

// fakeOOMKiller plays the kernel's OOM killer on a mem-fill: while the
// fill's limit is on it ends the next of victims (oom and oom_kill in the
// group's memory.events, and in the Shell's own group's with shellToo).
// The Shell takes that death in once the limit is off again, or 300 ms
// after the kill if it stays on; atKill and atTakeIn are memory.max then.
// notSystem: the Shell does not take it as a kill for the system's memory.
type fakeOOMKiller struct {
	c                   *Core
	base                string
	victims             []*App
	shellToo, notSystem bool
	kills               int64
	atKill, atTakeIn    []string
}

func (k *fakeOOMKiller) start() { k.c.Post(k.watch) }

func (k *fakeOOMKiller) watch() {
	if len(k.victims) == 0 {
		return
	}
	limit := cgRead(filepath.Join(k.base, "memory.max"))
	if limit == "max" {
		postSoon(k.c, k.watch)
		return
	}
	a := k.victims[0]
	k.victims, k.kills, k.atKill = k.victims[1:], k.kills+1, append(k.atKill, limit)
	setKey(filepath.Join(k.base, "memory.events"), "oom", k.kills)
	setKey(filepath.Join(k.base, "memory.events"), "oom_kill", k.kills)
	if k.shellToo {
		setKey(filepath.Join(k.base, "shell", "memory.events"), "oom_kill", k.kills)
	}
	give := time.Now().Add(300 * time.Millisecond)
	var takeIn func()
	takeIn = func() {
		limit := cgRead(filepath.Join(k.base, "memory.max"))
		if limit != "max" && time.Now().Before(give) {
			postSoon(k.c, takeIn)
			return
		}
		k.atTakeIn = append(k.atTakeIn, limit)
		a.running = false
		if !k.notSystem {
			k.c.lowMem.kernelKills++
		}
		postSoon(k.c, k.watch)
	}
	postSoon(k.c, takeIn)
}

// At its limit the group has the kernel kill again on any allocation in it,
// the renderer's too: mem-fill stops at the kernel's kill and takes the
// limit off until the Shell has taken the death in. Before, it filled on
// until the Shell saw the app gone and left the limit on until it
// returned: on QEMU (chain r112) the kernel then ended a second process of
// the Shell's group, phone-mediad on one image and phone-storesrv on the
// other.
func TestMemFillLiftsTheLimitAtTheKill(t *testing.T) {
	c, base := memFillCore(t)
	k := &fakeOOMKiller{c: c, base: base, victims: []*App{c.appByID("com.test.frozen")}}
	k.start()
	var out strings.Builder
	if err := (&Runner{C: c, Out: &out}).memFill("com.test.frozen 64"); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if want := []string{"34603008"}; !slices.Equal(k.atKill, want) {
		t.Errorf("memory.max at the kill %q, want %q", k.atKill, want)
	}
	if want := []string{"max"}; !slices.Equal(k.atTakeIn, want) {
		t.Errorf("memory.max while the Shell took the death in %q, want %q", k.atTakeIn, want)
	}
	if !strings.Contains(out.String(), "com.test.frozen after 1 MB") {
		t.Errorf("filled on after the kill:\n%s", out.String())
	}
	if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
		t.Errorf("memory.max afterwards %q, want max", got)
	}
}

// The kernel's OOM killer must take the apps named in their order, and
// nothing else: no app out of turn, none of the Shell's own group.
func TestMemFillTakesTheAppsInTheirOrder(t *testing.T) {
	for _, tc := range []struct {
		name, arg string
		victims   []string
		shellToo  bool
		want      string // in the error; "" none
	}{
		{"in order", "com.test.frozen com.test.bg 64", []string{"com.test.frozen", "com.test.bg"}, false, ""},
		{"out of order", "com.test.frozen com.test.bg 64", []string{"com.test.bg", "com.test.frozen"}, false, "com.test.bg ended before com.test.frozen"},
		{"the foreground", "com.test.frozen com.test.bg 64", []string{"com.test.frozen", "com.test.fg"}, false, "com.test.fg ended before com.test.bg"},
		{"the Shell's group", "com.test.frozen 64", []string{"com.test.frozen"}, true, "of the Shell's own group"},
		{"nothing", "com.test.frozen 4", nil, false, "ended nothing after 4 MB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, base := memFillCore(t)
			k := &fakeOOMKiller{c: c, base: base, shellToo: tc.shellToo}
			for _, id := range tc.victims {
				k.victims = append(k.victims, c.appByID(id))
			}
			k.start()
			var out strings.Builder
			err := (&Runner{C: c, Out: &out}).memFill(tc.arg)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("%v\n%s", err, out.String())
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error %v, want %q\n%s", err, tc.want, out.String())
			}
			if tc.want == "" {
				for _, id := range tc.victims {
					if !strings.Contains(out.String(), id+" after 1 MB (memory.events max +0 oom +1 oom_kill +1)") {
						t.Errorf("no line for %s:\n%s", id, out.String())
					}
				}
				if !slices.Equal(k.atTakeIn, []string{"max", "max"}) {
					t.Errorf("memory.max while the Shell took the deaths in %q", k.atTakeIn)
				}
			}
			if got := cgRead(filepath.Join(base, "memory.max")); got != "max" {
				t.Errorf("memory.max afterwards %q, want max", got)
			}
		})
	}
}
