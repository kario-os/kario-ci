package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The decoders step reads each ffprobe and ffmpeg in /proc: one an
// instance of phone-decoders@ started passes; one as audiod started it
// before (its user and groups, its place for the OOM killer, its unit's
// cgroup without a bound) fails on each; one that ended after decoders
// watch saw it still counts; without the image's socket unit it checks
// nothing.
func TestDecodersStep(t *testing.T) {
	if !alone(t) {
		return
	}
	root := t.TempDir()
	decodersProc, decodersCgroup = filepath.Join(root, "proc"), filepath.Join(root, "cgroup")
	decodersUnit = filepath.Join(root, "phone-decoders.socket")
	instance := `/system.slice/system-phone\x2ddecoders.slice/phone-decoders@3-412-9804.service`
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proc := func(pid int, comm, id, groups, oom, cgroup string) {
		dir := filepath.Join(decodersProc, fmt.Sprint(pid))
		write(filepath.Join(dir, "comm"), comm+"\n")
		write(filepath.Join(dir, "stat"), fmt.Sprintf("%d (%s) S 1 %d %d 0 -1 4194560 300 0 0 0 2 1 0 0 20 0 1 0 %d 0 0\n",
			pid, comm, pid, pid, 1000+pid))
		ids := strings.Repeat("\t"+id, 4)
		write(filepath.Join(dir, "status"), fmt.Sprintf("Name:\t%s\nUid:%s\nGid:%s\nFDSize:\t64\nGroups:\t%s\n", comm, ids, ids, groups))
		write(filepath.Join(dir, "oom_score_adj"), oom+"\n")
		write(filepath.Join(dir, "cgroup"), "0::"+cgroup+"\n")
	}
	write(filepath.Join(decodersCgroup, instance, "pids.max"), "64\n")
	write(filepath.Join(decodersCgroup, "system.slice", "phone-audiod.service", "pids.max"), "max\n")
	proc(1, "systemd", "0", "", "0", "/init.scope")
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	step := func(arg string) error {
		t.Helper()
		out.Reset()
		return r.step("decoders", arg)
	}

	if err := step("watch"); err != nil || out.Len() > 0 {
		t.Errorf("decoders watch without the unit: %v, %q", err, out.String())
	}
	if err := step(""); err != nil || !strings.Contains(out.String(), "PHONE-DECODER: none checked: no "+decodersUnit) {
		t.Errorf("decoders without the unit: %v, %q", err, out.String())
	}
	write(decodersUnit, "[Socket]\n")
	if err := step("50"); err == nil || err.Error() != "no decoder (ffprobe, ffmpeg) ran in 50 ms" {
		t.Errorf("no decoder: %v", err)
	}

	proc(500, "ffmpeg", "9901", "", "1000", instance)
	if err := step("watch"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(decodersProc, "500")); err != nil {
		t.Fatal(err)
	}
	proc(501, "ffprobe", "9901", "", "1000", instance)
	if err := step("5000"); err != nil {
		t.Errorf("confined decoders: %v", err)
	}
	if want := "PHONE-DECODER: ffmpeg pid 500 uid 9901/9901/9901/9901 gid 9901/9901/9901/9901 groups none " +
		"oom_score_adj 1000 cgroup " + instance + " pids.max 64\n"; !strings.HasPrefix(out.String(), want) {
		t.Errorf("printed %q, want it to begin with %q", out.String(), want)
	}
	if !strings.Contains(out.String(), "PHONE-DECODER: ffprobe pid 501 ") || r.decoders != nil {
		t.Errorf("printed %q; watch left %v", out.String(), r.decoders)
	}

	proc(600, "ffmpeg", "9804", "29 9802 9804", "0", "/system.slice/phone-audiod.service")
	err := step("")
	for _, want := range []string{"ffmpeg 600: it runs as 9804/9804/9804/9804, not the decoders' user 9901",
		"ffmpeg 600: its group is 9804/9804/9804/9804, not 9901", "ffmpeg 600: it has the groups 29,9802,9804",
		"ffmpeg 600: its oom_score_adj is 0, not 1000",
		"ffmpeg 600: its cgroup /system.slice/phone-audiod.service is no instance of phone-decoders@",
		"ffmpeg 600: its cgroup's pids.max is max"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("audiod's own ffmpeg: %v, want %q", err, want)
		}
	}
	if err != nil && strings.Contains(err.Error(), "ffprobe 501") {
		t.Errorf("the confined one failed too: %v", err)
	}
	if err := step("soon"); err == nil || err.Error() != "usage: decoders watch | decoders [ms]" {
		t.Errorf("decoders soon: %v", err)
	}
}
