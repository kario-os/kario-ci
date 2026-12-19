package shell

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The kernel step's sysctl, absent and log forms read the running kernel
// itself, not the Shell's probe of it: the kernel's hardening baseline
// (24-sku-framework.md §8.10.8) is the kernel's configuration and
// systemd-sysctl's settings, which the Shell neither makes nor needs.

// procSys is the kernel's sysctls (a test's directory instead).
var procSys = "/proc/sys"

// kernelLogLines is this boot's kernel log (journalKernelLog; a test's
// lines instead).
var kernelLogLines = journalKernelLog

// errNoKernelLines: journalctl printed none of this boot's kernel lines.
var errNoKernelLines = errors.New("journalctl printed none of this boot's kernel lines")

// kernelLogAgain is the wait before the log form reads the journal again
// after a read with none of the kernel's lines.
var kernelLogAgain = time.Second

// journalKernelLog is this boot's kernel log: the journal's, which holds
// the whole boot where the kernel's ring buffer may have wrapped since.
// Only the kernel's own lines: one written to /dev/kmsg is LOG_USER's. A
// boot always has some, so none is errNoKernelLines with what journalctl
// said on stderr: it leaves out a journal file it cannot read ("is
// truncated, ignoring file") and still exits 0 (40-testing.md §13.8).
func journalKernelLog() ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, "journalctl", "--no-pager", "-q", "-b", "-o", "cat",
		"_TRANSPORT=kernel", "SYSLOG_FACILITY=0")
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	said := strings.TrimSpace(stderr.String())
	if len(said) > 512 {
		said = said[:512] + "..."
	}
	if said == "" {
		said = "nothing on stderr"
	}
	if err != nil {
		return nil, fmt.Errorf("journalctl: %w (%s)", err, said)
	}
	if strings.TrimSpace(string(out)) == "" {
		return nil, fmt.Errorf("%w (%s)", errNoKernelLines, said)
	}
	return strings.Split(string(out), "\n"), nil
}

// kernelReadStep runs the kernel step's sysctl, absent and log forms;
// handled is false for its other forms.
func (r *Runner) kernelReadStep(arg string) (handled bool, err error) {
	form, rest, _ := strings.Cut(strings.TrimSpace(arg), " ")
	rest = strings.TrimSpace(rest)
	switch form {
	case "sysctl":
		f := strings.Fields(rest)
		if len(f) < 2 {
			return true, fmt.Errorf("usage: kernel sysctl <key> <value>")
		}
		raw, err := os.ReadFile(filepath.Join(procSys, strings.ReplaceAll(f[0], ".", "/")))
		if err != nil {
			return true, err
		}
		got, want := strings.Join(strings.Fields(string(raw)), " "), strings.Join(f[1:], " ")
		fmt.Fprintf(r.Out, "PHONE-KERNEL-SYSCTL: %s = %s\n", f[0], got)
		if got != want {
			return true, fmt.Errorf("%s = %s, want %s", f[0], got, want)
		}
	case "absent":
		if rest == "" {
			return true, fmt.Errorf("usage: kernel absent <path>")
		}
		if _, err := os.Lstat(rest); err == nil {
			return true, fmt.Errorf("%s is there", rest)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}
	case "log":
		if rest == "" {
			return true, fmt.Errorf("usage: kernel log <text>")
		}
		lines, err := kernelLogLines()
		if errors.Is(err, errNoKernelLines) {
			// journalctl can leave out the file journald is writing to or
			// rotating as it reads (40-testing.md §13.8); a line the
			// journal lost is not there the second time either.
			fmt.Fprintf(r.Out, "PHONE-KERNEL-LOG-AGAIN: %v\n", err)
			time.Sleep(kernelLogAgain)
			lines, err = kernelLogLines()
		}
		if err != nil {
			return true, err
		}
		for _, l := range lines {
			if strings.Contains(l, rest) {
				fmt.Fprintf(r.Out, "PHONE-KERNEL-LOG: %s\n", l)
				return true, nil
			}
		}
		return true, fmt.Errorf("no line of this boot's kernel log holds %q (%d lines)", rest, len(lines))
	default:
		return false, nil
	}
	return true, nil
}
