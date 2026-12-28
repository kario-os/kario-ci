package appreview

import (
	"crypto/ed25519"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/appreview/devrun"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/tools/prebuilt"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "phone-shell" {
		os.Exit(fakeShell(os.Args[1:]))
	}
	if IsHelper() {
		HelperMain()
	}
	os.Exit(m.Run())
}

// testStore is a store whose root is dir/kariotest.pub and a developer
// it certified.
func testStore(t *testing.T, dir string) (string, pkg.Developer) {
	t.Helper()
	_, sk, _ := ed25519.GenerateKey(nil)
	s := &pkg.Store{Name: "kariotest", Key: sk}
	root := filepath.Join(dir, "kariotest.pub")
	if err := os.WriteFile(root, []byte(s.Keys().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	pub, dk, _ := ed25519.GenerateKey(nil)
	cert, err := s.Certify("reviewtest", pub)
	if err != nil {
		t.Fatal(err)
	}
	return root, pkg.Developer{Key: dk, Cert: cert}
}

// sourceApp is a JavaScript app's package source in dir/name.
func sourceApp(t *testing.T, dir, name, manifest, main string) string {
	t.Helper()
	src := filepath.Join(dir, name)
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{"manifest.json": manifest, "main.js": main} {
		if err := os.WriteFile(filepath.Join(src, f), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func packed(t *testing.T, src string, dev pkg.Developer) string {
	t.Helper()
	raw, err := pkg.Build(src, dev)
	if err != nil {
		t.Fatal(err)
	}
	out := src + ".phoneapp"
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

const cleanMain = `import * as kario from "kario";
let n = 0;
const page = () => ({
  id: "main",
  title: "Counter",
  body: [
    { kind: "text", text: "Count " + n },
    { kind: "item", id: "inc", title: "Add one", actions: [{ id: "inc", label: "Add one", primary: true }] },
    { kind: "item", id: "more", title: "More", actions: [{ id: "more", label: "More", primary: true }] },
    { kind: "input", id: "q" },
  ],
  actions: [{ id: "zero", label: "Reset" }],
});
kario.on("start", () => kario.reset(page()));
kario.on("action", (e) => {
  if (e.action === "more") {
    kario.push({ id: "more", title: "More", body: [{ kind: "text", text: "Nothing more" }] });
    return;
  }
  n = e.action === "inc" ? n + 1 : 0;
  kario.update(page());
});
`

// The review on example apps, each form factor in the headless Shell: the
// app built to misbehave (examples/reviewbad) is rejected for its
// advertising network, with its undeclared destination, its crash, its
// undeclared permission and its notification in the report; an app that
// throws as it starts is flagged; a plain counter is clean. Each run stays
// within its time (the cost is logged: what a submission takes of the
// host).
func TestReviewApps(t *testing.T) {
	if testing.Short() {
		t.Skip("drives apps in the Shell for a minute")
	}
	prefix := prebuilt.Prefix(t)
	cli := filepath.Join(prebuilt.Root(), "build", "bin", "kario")
	if _, err := os.Stat(cli); err != nil {
		t.Skip("no build/bin/kario (make build)")
	}
	dir := t.TempDir()
	defer func() {
		if !t.Failed() {
			return
		}
		files, _ := filepath.Glob(filepath.Join(dir, "work-*", "*.log"))
		more, _ := filepath.Glob(filepath.Join(dir, "work-*", "*.json"))
		for _, f := range append(files, more...) {
			raw, _ := os.ReadFile(f)
			t.Logf("%s:\n%s", f, tail(string(raw), 4000))
		}
	}()
	root, dev := testStore(t, dir)
	bad := filepath.Join(dir, "reviewbad")
	if out, err := exec.Command(cli, "build", "-q", "-o", bad, filepath.Join(prebuilt.Root(), "examples", "reviewbad")).CombinedOutput(); err != nil {
		t.Fatalf("kario build: %v\n%s", err, out)
	}
	review := func(name, path string, secs int, devices ...string) *Report {
		t.Helper()
		start := time.Now()
		rep, err := Run(Options{Package: path, Root: root, Prefix: prefix, Devices: devices, Seconds: secs, Seed: 7,
			Work: filepath.Join(dir, "work-"+name), Cgroup: os.Getenv(cgroupEnv), Log: tlog{t}})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Network.Isolation == "none" {
			t.Skipf("no sandbox on this host: %s", rep.Network.Why)
		}
		n := max(1, len(devices))
		if devices == nil {
			n = len(Devices)
		}
		t.Logf("%s: %s; isolation %s %s; wall %d ms, CPU %d ms, max RSS %d KB for %d form factors of %d s; sandbox %+v; errors %q",
			name, rep.Summary(), rep.Network.Isolation, rep.Network.Why, rep.Cost.WallMS, rep.Cost.CPUMS, rep.Cost.MaxRSSKB, n, secs, rep.Sandbox, rep.Errors)
		if len(rep.Devices) != n {
			t.Fatalf("%s: %d runs of %d: %q", name, len(rep.Devices), n, rep.Errors)
		}
		// The bound: each form factor's drive, its Shell's start and end,
		// and the install, with room for a slow host.
		if limit := time.Duration(n) * (time.Duration(secs)*time.Second + 45*time.Second); time.Since(start) > limit {
			t.Errorf("%s: took %v, over %v", name, time.Since(start), limit)
		}
		for _, run := range rep.Devices {
			if run.Install != "" || run.App == "" {
				t.Errorf("%s on %s: install %q", name, run.Device, run.Install)
			}
			if run.MS > int64(secs)*1000+3000 {
				t.Errorf("%s on %s: drove %d ms for %d s", name, run.Device, run.MS, secs)
			}
		}
		return rep
	}

	rep := review("reviewbad", packed(t, bad, dev), 10)
	if rep.Verdict != Reject || rep.Reasons[0].Kind != KindAds || !strings.Contains(strings.Join(rep.Reasons[0].Evidence, " "), "pangolin-sdk-toutiao.com") {
		t.Errorf("reviewbad: %s %+v", rep.Verdict, rep.Reasons)
	}
	reason := func(kind string) *Reason {
		for i := range rep.Reasons {
			if rep.Reasons[i].Kind == kind {
				return &rep.Reasons[i]
			}
		}
		return nil
	}
	if r := reason(KindUnexplained); r == nil || !strings.Contains(strings.Join(r.Evidence, " "), "collect.example-metrics.net") {
		t.Errorf("reviewbad: the collector: %+v", rep.Reasons)
	}
	some := func(f func(devrun.Run) bool) bool { return slices.ContainsFunc(rep.Devices, f) }
	if !some(func(r devrun.Run) bool {
		return slices.ContainsFunc(r.Exits, func(e devrun.Exit) bool { return e.Crash })
	}) {
		t.Errorf("reviewbad: no crash seen")
	}
	if !some(func(r devrun.Run) bool {
		return slices.ContainsFunc(r.Permissions, func(p devrun.Permission) bool { return p.Perm == "contacts" && !p.Declared && p.Cap == "contacts.list" })
	}) || reason(KindNoPurpose) == nil {
		t.Errorf("reviewbad: the undeclared permission: %+v", rep.Reasons)
	}
	if !some(func(r devrun.Run) bool {
		return slices.ContainsFunc(r.Interruptions, func(e devrun.Event) bool { return e.Kind == devrun.PageByItself && e.Text != "" })
	}) {
		t.Errorf("reviewbad: the offer was not seen to come by itself")
	}
	if !some(func(r devrun.Run) bool {
		return len(r.Notifications) > 0 && r.Actions.Tried > 0 && len(r.Screens) > 0 && r.FirstPage >= 0
	}) {
		t.Errorf("reviewbad: no notification, action tried or screen")
	}
	if len(rep.Native) != 0 || len(rep.Malware) != 0 {
		t.Errorf("reviewbad: native %+v malware %+v", rep.Native, rep.Malware)
	}

	crash := packed(t, sourceApp(t, dir, "crasher",
		`{"id": "com.example.crasher", "name": "Crasher", "version": "1.0", "runtime": "js", "main": "main.js", "permissions": []}`,
		`throw new Error("reviewtest: fails as it starts");`+"\n"), dev)
	rep = review("crasher", crash, 4, "bar-t9")
	if rep.Verdict != Flag || reason(KindLaunchCrash) == nil || len(rep.Devices[0].Exits) == 0 || rep.Devices[0].FirstPage >= 0 {
		t.Errorf("crasher: %s %+v %+v", rep.Verdict, rep.Reasons, rep.Devices[0].Exits)
	}

	clean := packed(t, sourceApp(t, dir, "counter",
		`{"id": "com.example.counter", "name": "Counter", "version": "1.0", "runtime": "js", "main": "main.js", "permissions": []}`, cleanMain), dev)
	rep = review("counter", clean, 6)
	if rep.Verdict != Clean || len(rep.Destinations) != 0 {
		t.Errorf("counter: %s %+v %+v", rep.Verdict, rep.Reasons, rep.Destinations)
	}
	for _, run := range rep.Devices {
		if len(run.Exits) != 0 || len(run.Interruptions) != 0 || run.Actions.Seen < 3 || run.Actions.Tried < 3 || len(run.Screens) < 2 {
			t.Errorf("counter on %s: exits %+v interruptions %+v actions %+v screens %d", run.Device, run.Exits, run.Interruptions, run.Actions, len(run.Screens))
		}
	}
}

type tlog struct{ t *testing.T }

func (l tlog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
