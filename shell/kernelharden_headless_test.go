package shell

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The kernel hardening case's steps read the running kernel: a sysctl's
// value (its dots the directories of /proc/sys), a file the kernel must
// not show, a line of this boot's kernel log.
func TestKernelReadStep(t *testing.T) {
	if !alone(t) {
		return
	}
	procSys = t.TempDir()
	for key, v := range map[string]string{"kernel/dmesg_restrict": "1\n", "kernel/kptr_restrict": "0\n",
		"kernel/yama/ptrace_scope": "1\n", "kernel/printk": "4\t4\t1\t7\n"} {
		_ = os.MkdirAll(filepath.Join(procSys, filepath.Dir(key)), 0o755)
		if err := os.WriteFile(filepath.Join(procSys, key), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kernelLogLines = func() ([]string, error) {
		return []string{"Booting Linux on physical CPU 0x0000000000 [0x411fd070]", "KASLR enabled", ""}, nil
	}
	there := filepath.Join(t.TempDir(), "kcore")
	if err := os.WriteFile(there, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	for _, tc := range []struct{ arg, err, out string }{
		{"sysctl kernel.dmesg_restrict 1", "", "PHONE-KERNEL-SYSCTL: kernel.dmesg_restrict = 1\n"},
		{"sysctl kernel.yama.ptrace_scope 1", "", "PHONE-KERNEL-SYSCTL: kernel.yama.ptrace_scope = 1\n"},
		{"sysctl kernel.kptr_restrict 1", "kernel.kptr_restrict = 0, want 1", "PHONE-KERNEL-SYSCTL: kernel.kptr_restrict = 0\n"},
		{"sysctl kernel.printk 4 4 1 7", "", "PHONE-KERNEL-SYSCTL: kernel.printk = 4 4 1 7\n"},
		{"sysctl kernel.unprivileged_bpf_disabled 1", "no such file", ""},
		{"sysctl kernel.dmesg_restrict", "usage: kernel sysctl <key> <value>", ""},
		{"absent " + filepath.Join(filepath.Dir(there), "gone"), "", ""},
		{"absent " + there, there + " is there", ""},
		{"log KASLR enabled", "", "PHONE-KERNEL-LOG: KASLR enabled\n"},
		{"log KASLR disabled", `no line of this boot's kernel log holds "KASLR disabled" (3 lines)`, ""},
		{"missing", "usage: kernel missing|fallback <name>...|none, or kernel sysctl|absent|log ...", ""},
	} {
		out.Reset()
		err := r.step("kernel", tc.arg)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("kernel %s: %v, want %q", tc.arg, err, tc.err)
		}
		if out.String() != tc.out {
			t.Errorf("kernel %s printed %q, want %q", tc.arg, out.String(), tc.out)
		}
	}
	kernelLogLines = func() ([]string, error) { return nil, errors.New("journalctl: exit status 1") }
	if err := r.step("kernel", "log KASLR enabled"); err == nil || !strings.Contains(err.Error(), "journalctl") {
		t.Errorf("no journal: %v", err)
	}
}

// journalctl leaves out a journal file it cannot read, says so on stderr
// alone and exits 0: the log step reads the journal once more, then fails
// with what it said, not as a kernel log without the line.
func TestKernelLogReadNothing(t *testing.T) {
	if !alone(t) {
		return
	}
	kernelLogAgain = 0
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	skipped := "Journal file /run/log/journal/27a9aef5d7b34001ba3395653914a657/system.journal is truncated, ignoring file."
	none := "journalctl printed none of this boot's kernel lines"
	read := filepath.Join(bin, "read")
	// first is what journalctl does on its first run, then on the others.
	first := func(script, then string) string {
		return "if [ -e '" + read + "' ]; then\n" + then + "else\ntouch '" + read + "'\n" + script + "fi\n"
	}
	for _, tc := range []struct{ name, script, err, out string }{
		{"the whole log", "echo 'Booting Linux on physical CPU 0x0000000000 [0x411fd070]'\necho 'KASLR enabled'\n", "", "PHONE-KERNEL-LOG: KASLR enabled\n"},
		{"a file left out once", first("echo '"+skipped+"' >&2\n", "echo 'KASLR enabled'\n"), "",
			"PHONE-KERNEL-LOG-AGAIN: " + none + " (" + skipped + ")\nPHONE-KERNEL-LOG: KASLR enabled\n"},
		{"a file left out twice", "echo '" + skipped + "' >&2\n", none + " (" + skipped + ")",
			"PHONE-KERNEL-LOG-AGAIN: " + none + " (" + skipped + ")\n"},
		{"nothing at all", "", none + " (nothing on stderr)", "PHONE-KERNEL-LOG-AGAIN: " + none + " (nothing on stderr)\n"},
		{"the line lost", first("", "echo 'Booting Linux on physical CPU 0x0000000000 [0x411fd070]'\n"),
			`no line of this boot's kernel log holds "KASLR enabled" (2 lines)`, "PHONE-KERNEL-LOG-AGAIN: " + none + " (nothing on stderr)\n"},
		{"journalctl failed", "echo 'Failed to get boot ID: No such file or directory' >&2\nexit 1\n",
			"journalctl: exit status 1 (Failed to get boot ID: No such file or directory)", ""},
	} {
		if err := os.WriteFile(filepath.Join(bin, "journalctl"), []byte("#!/bin/sh\n"+tc.script), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(read)
		out.Reset()
		err := r.step("kernel", "log KASLR enabled")
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
		if out.String() != tc.out {
			t.Errorf("%s printed %q, want %q", tc.name, out.String(), tc.out)
		}
	}
}
