package shellcmd

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/shell"
)

const parallelScript = "sleep 10\nsnap 00-boot\n#part a\n== a1\nsleep 10\n#part b\n== b1\nsleep 10\n#part a\n== a2\nsleep 10\n"

// fakePart stands in for a part's phone-shell: it records its arguments,
// writes the boot's and its own snapshot, a difference, its PNG hashes and
// a compatibility report, and leaves its cases (a2 failing when FAIL_A2 is
// set) for the parent.
const fakePart = `#!/bin/sh
echo "$*" > "$PHONE_PART_RESULT.args"
while [ $# -gt 0 ]; do
	case $1 in
	--parts) part=$2; shift ;;
	--snap-dir) snap=$2; shift ;;
	--pixel-dir) pix=$2; shift ;;
	--cts) cts=$2; shift ;;
	esac
	shift
done
mkdir -p "$snap/diff" "$pix"
echo boot > "$snap/00-boot.txt"
echo "$part" > "$snap/$part.txt"
echo "-$part" > "$snap/diff/$part.diff"
printf '{"renderer":"r","device":"d","snapshots":{"00-boot":"b","%s":"%s"}}' "$part" "$part" > "$pix/snapshots.json"
echo "{}" > "$cts"
echo "the part $part ran, see $snap/diff/$part.diff"
case $part in
a) a2=PASS; [ -n "${FAIL_A2:-}" ] && a2=FAIL
   echo '{"cases":[{"name":"a1","status":"PASS","seconds":1},{"name":"a2","status":"'$a2'","seconds":2,"message":"line 11"}],"snaps":{"text same":2,"text differ":1},"pixel_baselines":"base.json"}' > "$PHONE_PART_RESULT"
   [ "$a2" = PASS ] ;;
b) echo '{"cases":[{"name":"b1","status":"PASS","seconds":3}],"snaps":{"text same":1}}' > "$PHONE_PART_RESULT" ;;
esac
`

// --parallel: every part in a phone-shell of its own; their snapshots,
// PNG hashes and cases (in the script's order) come together in the run's
// directories and JUnit report, and their output names the run's
// directories; a compatibility report a part beside the run's path; a
// failed case fails the run; --only runs the parts with a case it selects.
func TestParallelParts(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "phone-shell")
	if err := os.WriteFile(self, []byte(fakePart), 0o755); err != nil {
		t.Fatal(err)
	}
	snap, pix, junit, cts := filepath.Join(dir, "snapshots"), filepath.Join(dir, "pixel"), filepath.Join(dir, "junit.xml"), filepath.Join(dir, "cts-report.json")
	if err := os.MkdirAll(filepath.Join(snap, "diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, "diff", "old.diff"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	p := parallelRun{self: self, args: withoutFlag([]string{"--selftest", "--parallel", "--baselines", "b", "-parallel=true"}, "parallel"),
		script: parallelScript, snapDir: snap, pixelDir: pix, junit: junit, cts: cts, out: &out}
	t.Setenv("FAIL_A2", "")
	if !p.run() {
		t.Fatalf("the parts passed, the run failed:\n%s", out.String())
	}
	if want := "see " + filepath.Join(snap, "diff", "a.diff"); !strings.Contains(out.String(), want) || strings.Contains(out.String(), "/parts/") {
		t.Errorf("a part's paths are not the run's (%q):\n%s", want, out.String())
	}
	for _, f := range []string{"00-boot.txt", "a.txt", "b.txt", "diff/a.diff", "diff/b.diff"} {
		if _, err := os.Stat(filepath.Join(snap, f)); err != nil {
			t.Errorf("snapshots: %v", err)
		}
	}
	for _, gone := range []string{filepath.Join(snap, "diff", "old.diff"), filepath.Join(snap, "parts"), filepath.Join(pix, "parts")} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s is still there", gone)
		}
	}
	var m struct{ Snapshots map[string]string }
	raw, _ := os.ReadFile(filepath.Join(pix, shell.RunManifest))
	if err := json.Unmarshal(raw, &m); err != nil || len(m.Snapshots) != 3 || m.Snapshots["b"] != "b" {
		t.Errorf("the run manifest %s (%v)", raw, err)
	}
	raw, _ = os.ReadFile(junit)
	if a1, b1, a2 := strings.Index(string(raw), `"a1"`), strings.Index(string(raw), `"b1"`), strings.Index(string(raw), `"a2"`); a1 < 0 || !(a1 < b1 && b1 < a2) {
		t.Errorf("JUnit not in the script's order:\n%s", raw)
	}
	for _, part := range []string{"a", "b"} {
		if _, err := os.Stat(partReport(cts, part)); err != nil {
			t.Errorf("compatibility report: %v", err)
		}
	}
	t.Setenv("FAIL_A2", "1")
	if p.run() {
		t.Error("a failed case passed the run")
	}

	p.only = regexp.MustCompile("^b")
	parts, err := p.selected()
	if err != nil || !slices.Equal(parts, []string{"b"}) {
		t.Errorf("--only ^b runs %v (%v)", parts, err)
	}
}

const recordScript = "snap 00-boot\n#part a\n== a1\nsnap a\n== a2\nrequire-reboot\nsnap a2\n#part b\n== b1\nsnap b\n"

// recordPart stands in for a part's phone-shell of a recording run: it
// records the boot's snapshot and its own into the baselines it is given
// last (part b the boot's otherwise with CLASH set), as text and as pixel
// hashes; part a's case a2 skips. It leaves its arguments and its copy's
// rules in $SEEN.
const recordPart = `#!/bin/sh
args="$*"
while [ $# -gt 0 ]; do
	case $1 in
	--parts) part=$2; shift ;;
	--baselines) base=$2; shift ;;
	esac
	shift
done
echo "$args" > "$SEEN/$part.args"
cp "$base/unstable.txt" "$SEEN/$part.rules"
mkdir -p "$base/text/bar-t9" "$base/pixel/r"
boot=boot
[ "$part" = b ] && [ -n "${CLASH:-}" ] && boot=other
echo $boot > "$base/text/bar-t9/00-boot.txt"
echo "$part" > "$base/text/bar-t9/$part.txt"
printf '{"renderer":"r","device":"bar-t9","snapshots":{"00-boot":"%s","%s":"%s"}}' $boot "$part" "$part" > "$base/pixel/r/bar-t9.json"
echo "recorded into $base/pixel/r/bar-t9.json"
case $part in
a) echo '{"cases":[{"name":"a1","status":"PASS","seconds":1},{"name":"a2","status":"SKIP","seconds":0,"message":"needs reboot "}],"snaps":{"text recorded":2,"pixel recorded":2},"pixel_baselines":"'$base/pixel/r/bar-t9.json'"}' > "$PHONE_PART_RESULT" ;;
b) echo '{"cases":[{"name":"b1","status":"PASS","seconds":3}],"snaps":{"text recorded":2,"pixel recorded":2}}' > "$PHONE_PART_RESULT" ;;
esac
`

// --update-baselines with --parallel: each part records into a copy of
// the baselines of its own (their rules, given as its last --baselines),
// where no other part writes, and the parent puts them together: the
// snapshots of every part are recorded (a serial run stopped by a failed
// case never reached the later parts', night pass 477), those of a case
// every part skipped keep their baselines and are named, those the script
// no longer takes go; a part's output names the baselines, not its copy.
// Two parts that took the same snapshot otherwise fail the run and leave
// its baseline as it was.
func TestParallelRecords(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "phone-shell")
	if err := os.WriteFile(self, []byte(recordPart), 0o755); err != nil {
		t.Fatal(err)
	}
	base, seen := filepath.Join(dir, "baselines"), t.TempDir()
	t.Setenv("SEEN", seen)
	text := filepath.Join(base, "text", "bar-t9")
	manifest := filepath.Join(base, "pixel", "r", "bar-t9.json")
	if err := os.MkdirAll(text, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"a": "stale\n", "a2": "old\n", "gone": "x\n"} {
		if err := os.WriteFile(filepath.Join(text, name+".txt"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{shell.UnstableFile: "a2 mask (\\d+)\n", manifest: `{"renderer":"r","device":"bar-t9","snapshots":{"a":"stale","a2":"old","gone":"x"}}`}
	for f, s := range files {
		if !filepath.IsAbs(f) {
			f = filepath.Join(base, f)
		}
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := shell.LoadBaselines(base, "bar-t9")
	if err != nil {
		t.Fatal(err)
	}
	b.Update, b.PixelDir = true, filepath.Join(dir, "pixel")
	var out strings.Builder
	p := parallelRun{self: self, args: []string{"--selftest", "--update-baselines", "--baselines", base}, script: recordScript,
		snapDir: filepath.Join(dir, "snapshots"), pixelDir: b.PixelDir, out: &out, record: b}
	t.Setenv("CLASH", "")
	if !p.run() {
		t.Fatalf("recording failed:\n%s", out.String())
	}
	read := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(text, name+".txt"))
		return string(raw)
	}
	if read("00-boot") != "boot\n" || read("a") != "a\n" || read("b") != "b\n" || read("a2") != "old\n" || read("gone") != "" {
		t.Errorf("text: 00-boot %q a %q b %q a2 %q gone %q", read("00-boot"), read("a"), read("b"), read("a2"), read("gone"))
	}
	var m struct{ Snapshots map[string]string }
	raw, _ := os.ReadFile(manifest)
	if err := json.Unmarshal(raw, &m); err != nil || !maps.Equal(m.Snapshots, map[string]string{"00-boot": "boot", "a": "a", "b": "b", "a2": "old"}) {
		t.Errorf("pixel manifest %s (%v)", raw, err)
	}
	for _, want := range []string{
		"PHONE-SNAPSHOTS-NOT-RECORDED: text 1 of 4, their baselines as they were: a2 (its case was skipped: needs reboot)\n",
		"PHONE-SNAPSHOTS-NOT-RECORDED: pixel 1 of 4, their baselines as they were: a2 (its case was skipped: needs reboot)\n",
		"recorded into " + manifest + "\n",
		"PHONE-SNAPSHOTS-PIXEL: baselines " + manifest + ";",
		"PHONE-SNAPSHOTS: pixel dropped 1, pixel recorded 4, text dropped 1, text recorded 4\n",
		"PHONE-SELFTEST-RESULT: PASS (2/2 cases)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), ".baselines/") || strings.Contains(out.String(), "UNCOMPARED") {
		t.Errorf("a copy's path, or the run judged as a compared one:\n%s", out.String())
	}
	for _, part := range []string{"a", "b"} {
		args, _ := os.ReadFile(filepath.Join(seen, part+".args"))
		rules, _ := os.ReadFile(filepath.Join(seen, part+".rules"))
		f := strings.Fields(string(args))
		if len(f) < 2 || f[len(f)-2] != "--baselines" || filepath.Base(f[len(f)-1]) != part+".baselines" || string(rules) != files[shell.UnstableFile] {
			t.Errorf("part %s: args %q, rules %q", part, args, rules)
		}
	}

	out.Reset()
	t.Setenv("CLASH", "1")
	if p.run() {
		t.Fatalf("a clash passed:\n%s", out.String())
	}
	if want := "PHONE-SNAPSHOTS-CLASH: text 00-boot: the parts a and b took it differently; its baseline is as it was\n"; !strings.Contains(out.String(), want) || read("00-boot") != "boot\n" {
		t.Errorf("00-boot %q, want %q in\n%s", read("00-boot"), want, out.String())
	}
}

// noBaselinesPart stands in for a part's phone-shell on a machine whose
// fonts have no pixel baselines: its case passes, it compares nothing.
const noBaselinesPart = `#!/bin/sh
while [ $# -gt 0 ]; do
	case $1 in --parts) part=$2; shift ;; esac
	shift
done
printf '{"cases":[{"name":"%s1","status":"PASS","seconds":1}],"snaps":{"pixel without baselines":2,"pixel not compared":1},"pixel_missing":"%s"}' "$part" "$MISSING" > "$PHONE_PART_RESULT"
`

// A parallel run that compares no pixel snapshot, there being no baselines
// for its fonts, fails with one line, the parent's (its parts leave the
// judging to it), unless it only draws (--uncompared-ok).
func TestParallelUncompared(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "phone-shell")
	if err := os.WriteFile(self, []byte(noBaselinesPart), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MISSING", "this run's fonts are af8618ca, b/pixel/phone-paint has bar-t9's for the fonts 89bf499c")
	var out strings.Builder
	p := parallelRun{self: self, args: []string{"--selftest", "--baselines", "b"}, script: parallelScript,
		pixelDir: filepath.Join(dir, "pixel"), out: &out, judge: true}
	if p.run() {
		t.Fatalf("a run that compared nothing passed:\n%s", out.String())
	}
	want := "PHONE-SNAPSHOTS-UNCOMPARED: no pixel snapshot compared (4 without baselines, 2 skipped): this run's fonts are af8618ca, b/pixel/phone-paint has bar-t9's for the fonts 89bf499c;"
	if n := strings.Count(out.String(), "UNCOMPARED"); n != 1 || !strings.Contains(out.String(), want) ||
		!strings.Contains(out.String(), "PHONE-SELFTEST-RESULT: FAIL (2/2 cases)") {
		t.Errorf("%d lines, want one with %q:\n%s", n, want, out.String())
	}

	out.Reset()
	p.judge = false
	if !p.run() || strings.Contains(out.String(), "UNCOMPARED") {
		t.Errorf("only drawing:\n%s", out.String())
	}
}

// stepsPart stands in for a part's phone-shell whose renderer timed its
// steps: part b's drew a frame whose motion never settled.
const stepsPart = `#!/bin/sh
while [ $# -gt 0 ]; do
	case $1 in --parts) part=$2; shift ;; esac
	shift
done
echo '{"draw":[1],"transition":[]}' > "$PHONE_PAINT_STEPS"
[ "$part" = b ] && echo '{"draw":[1,2],"transition":[],"unsettled":["scroll"],"screen":"messages/chat"}' >> "$PHONE_PAINT_STEPS"
printf '{"cases":[{"name":"%s1","status":"PASS","seconds":1}]}' "$part" > "$PHONE_PART_RESULT"
`

// A frame whose motion never settled fails the run, with the screen and
// what still moved, though every case passed.
func TestParallelUnsettled(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "phone-shell")
	if err := os.WriteFile(self, []byte(stepsPart), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(shell.MotionStepsEnv, filepath.Join(dir, "motion.jsonl"))
	var out strings.Builder
	p := parallelRun{self: self, args: []string{"--selftest"}, script: parallelScript, out: &out}
	want := "PHONE-GUI-UNSETTLED: the motion never settled on messages/chat (scroll)\n"
	if p.run() || !strings.Contains(out.String(), want) || !strings.Contains(out.String(), "PHONE-SELFTEST-RESULT: FAIL (2/2 cases)") {
		t.Errorf("want a failed run with %q:\n%s", want, out.String())
	}
}

// A part's phone-shell gets the run's arguments but --parallel, its part,
// its own directories and report, and writes no JUnit report or PNGs of
// its own.
func TestParallelChildArgs(t *testing.T) {
	p := parallelRun{self: "/bin/true", args: withoutFlag([]string{"--cts", "r.json", "--parallel", "--gui", "auto", "--only", "x"}, "parallel"),
		snapDir: "s", pixelDir: "p", cts: "build/cts-report.json"}
	cmd, err := p.child("chat", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(cmd.Args[1:], " ")
	want := "--cts r.json --gui auto --only x --parts chat --junit= --print-png= --snap-dir s/parts/chat --pixel-dir p/parts/chat --cts build/cts-report-chat.json"
	if got != want {
		t.Errorf("args %q\nwant %q", got, want)
	}
}
