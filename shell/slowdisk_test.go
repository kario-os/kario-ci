package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/jsrt/nativetest"
)

// e2eSlowDiskEnv tells the child of TestCalDAVPartOnASlowDisk to run.
const e2eSlowDiskEnv = "KARIO_E2E_SLOW_DISK"

// slowDiskDelay is how much longer each fsync of the apps takes there.
const slowDiskDelay = "700"

// An app's storage is written on a thread of its own after the app has
// gone on (jsrt/src/store.c), and appstop ends an app with SIGKILL, which
// loses the write under way. The first case of #part caldav ended on
// deleting the event it had made, and the next case began with appstop
// com.phone.calendar: where the disk took a moment, the event came back
// at the calendar's next start, and with it its reminder, which that case
// then failed for leaving waiting (a whole make selftest on cirun,
// 2026-12-08). Here every fsync of the apps takes slowDiskDelay ms longer.
func TestCalDAVPartOnASlowDisk(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eSlowDiskEnv) != "" {
		calDAVPartSlowDisk(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eSlowDiskEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// calDAVPartSlowDisk is TestCalDAVPartOnASlowDisk in its child: the boot,
// then #part caldav, with the apps' fsyncs slowed (jsrt/testdata/slowfs).
// The sandbox lets an app read only its code's directories and write only
// its data directory: the library goes beside kario-jsrt, and the log into
// the calendar's directory.
func calDAVPartSlowDisk(t *testing.T) {
	built := nativetest.SlowFS(t)
	var log string
	c, svcs := e2eStackWith(t, func(_ string, cfg *Config) {
		lib := filepath.Join(cfg.AppBinDir, "slowfs.so")
		raw, err := os.ReadFile(built)
		if err == nil {
			err = os.WriteFile(lib, raw, 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		log = filepath.Join(cfg.StateDir, "apps", "com.phone.calendar", "slowfs.log")
		cfg.AppEnv = append(cfg.AppEnv, "LD_PRELOAD="+lib, "SLOWFS_DELAY_MS="+slowDiskDelay, "SLOWFS_LOG="+log)
	})
	script, err := SelectParts(SelftestScript, []string{"caldav"})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	ok := (&Runner{C: c, Out: &out, Scale: raceScale, KillService: svcs.kill}).Run(script)
	if raw, _ := os.ReadFile(log); !strings.Contains(string(raw), "worker fsync") {
		t.Fatalf("no app's storage write went through the slowed fsync (log %q):\n%s", raw, out.String())
	}
	if !ok {
		t.Fatalf("#part caldav with each fsync of the apps %s ms longer:\n%s", slowDiskDelay, out.String())
	}
	t.Log("\n" + out.String())
}

// e2eSlowChatEnv tells the child of TestChatTransferKeptOverAPartSwitch to
// run.
const e2eSlowChatEnv = "KARIO_E2E_SLOW_CHAT"

const (
	chatSampleID   = "com.example.chat"
	chatSampleExec = "phone-app-chat-sample"
	// slowChatCommit is how much longer each write of the chat sample's
	// store takes there, between its messages' logs and chats.json, the
	// summary that counts them: longer than Stop running's grace.
	slowChatCommit = 8 * time.Second
	// slowCommitNote is what the slowed chat logs at each of them.
	slowCommitNote = "slowcommit: chats.json held back"
	// imeSnap is the snapshot that shows the chat's conversation with
	// Zhang San after the part switch, the transfer last in it.
	imeSnap = "17-ime-pinyin"
)

// The chat sample writes its store on a goroutine of its own after the
// app has gone on (examples/chat-sample/store.go), and a part switch ends
// the apps the part left as Stop running does (stopPartApps). #part chat's
// first stretch ends on a transfer, #part apps comes next, and when the
// script comes back to #part chat the IME case opens the chat again,
// which reads the conversation from its store. A whole make selftest on
// the build machine, beside another tree's pixel selftest (2026-12-08),
// showed 17-ime-pinyin without the transfer: the end came while the store
// was still writing it, and Stop running's grace ran out on the busy disk
// before chats.json counted it. Here each write of the chat's chats.json
// takes slowChatCommit longer, and the script runs those cases with the
// part switch between them, the snapshot compared with its baseline.
func TestChatTransferKeptOverAPartSwitch(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end stack skipped in -short mode")
	}
	if os.Getenv(e2eSlowChatEnv) != "" {
		chatOverAPartSwitch(t)
		return
	}
	go stagedPrefix()
	t.Parallel()
	prefix, err := stagedPrefix()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(prefix), "run-"+t.Name())
	r := runChild(t, nil, e2eSlowChatEnv+"=1", e2ePrefixEnv+"="+prefix, e2eRunFileEnv+"="+file)
	reapChild(file)
	r.report(t)
}

// chatOverAPartSwitch is TestChatTransferKeptOverAPartSwitch in its child.
// The stack's prefix links the staged files: the slowed build replaces
// the link, not the file.
func chatOverAPartSwitch(t *testing.T) {
	slow := slowChatBuild(t)
	c, svcs := e2eStackWith(t, func(_ string, cfg *Config) {
		exe := filepath.Join(cfg.AppBinDir, chatSampleExec)
		raw, err := os.ReadFile(slow)
		if err == nil {
			err = os.Remove(exe)
		}
		if err == nil {
			err = os.WriteFile(exe, raw, 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
	script, only := chatOverAPartSwitchScript(t)
	b, err := LoadBaselines(filepath.Join("testdata", "snapshots"), "bar-qwerty")
	if err != nil {
		t.Fatal(err)
	}
	snaps := t.TempDir()
	var out strings.Builder
	ok := (&Runner{C: c, Out: &out, Scale: raceScale, KillService: svcs.kill, SnapDir: snaps, Baselines: b, Only: only}).Run(script)
	if raw, _ := os.ReadFile(filepath.Join(c.cfg.RunDir, chatSampleID+".log")); !strings.Contains(string(raw), slowCommitNote) {
		t.Fatalf("the chat's store wrote through no slowed commit (its log %q):\n%s", raw, out.String())
	}
	if !strings.Contains(out.String(), "  #part apps begins as on a fresh boot: stopped "+chatSampleID) {
		t.Fatalf("the part switch did not end the chat:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(snaps, imeSnap+".txt")); err != nil {
		t.Fatalf("%s not taken (%v):\n%s", imeSnap, err, out.String())
	}
	if !ok {
		diff, _ := os.ReadFile(filepath.Join(snaps, "diff", imeSnap+".diff"))
		var ends []string
		raw, _ := os.ReadFile(filepath.Join(c.cfg.RunDir, "shell.log"))
		for _, l := range strings.Split(string(raw), "\n") {
			if strings.Contains(l, chatSampleID+": still running") || strings.Contains(l, "app "+chatSampleID+" exited") {
				ends = append(ends, l)
			}
		}
		t.Fatalf("the chat's store %v slower:\n%s\n%s\nthe Shell on the chat's ends:\n%s", slowChatCommit, out.String(), diff, strings.Join(ends, "\n"))
	}
	t.Log("\n" + out.String())
}

// chatOverAPartSwitchScript is #part chat and #part apps up to the end of
// the IME case, and the cases to run in it: the transfer (its name says
// intent.invoke), the case before the IME case (it opens the chat on
// Zhang San's page) and the IME case (the one that takes imeSnap).
func chatOverAPartSwitchScript(t *testing.T) (string, *regexp.Regexp) {
	script, err := SelectParts(SelftestScript, []string{"chat", "apps"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(script, "\n")
	var before, cur, ime string
	end := len(lines)
	for i, l := range lines {
		if name, ok := strings.CutPrefix(l, "== "); ok {
			if ime != "" {
				end = i
				break
			}
			before, cur = cur, name
		}
		if strings.TrimSpace(l) == "snap "+imeSnap {
			ime = cur
		}
	}
	if ime == "" || before == "" {
		t.Fatalf("no case takes %s", imeSnap)
	}
	only := regexp.MustCompile(`^(.*intent\.invoke.*|` + regexp.QuoteMeta(before) + `|` + regexp.QuoteMeta(ime) + `)$`)
	return strings.Join(lines[:end], "\n"), only
}

// slowChatBuild builds the chat sample with each write of its chats.json
// slowChatCommit longer: a file that an overlay adds to the package, in
// this build only.
func slowChatBuild(t *testing.T) string {
	dir := t.TempDir()
	src := filepath.Join(dir, "slowcommit.go")
	code := fmt.Sprintf("package main\n\nimport (\n\t\"log\"\n\t\"time\"\n)\n\n"+
		"func init() {\n\tcommit := beforeCommit\n\tbeforeCommit = func() {\n\t\tlog.Print(%q)\n\t\ttime.Sleep(%d)\n\t\tcommit()\n\t}\n}\n",
		slowCommitNote, slowChatCommit)
	pkg, err := filepath.Abs(filepath.Join("..", "examples", "chat-sample"))
	if err != nil {
		t.Fatal(err)
	}
	overlay, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(pkg, "slowcommit.go"): src}})
	ov := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ov, overlay, 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, chatSampleExec)
	if err := leadRun("build the slowed chat sample", "go", "build", "-overlay", ov, "-o", exe, "github.com/kario-os/kario/examples/chat-sample"); err != nil {
		t.Fatal(err)
	}
	return exe
}
