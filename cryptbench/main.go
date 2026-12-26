package cryptbench

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const usage = `usage: phone-cryptbench [flags]                 check inline encryption, measure, leave a reference
       phone-cryptbench remount-inline PATH     remount PATH's file system with inlinecrypt
The checks of 43-phone-partitions.md §11.7 and the measurements of §11.8 on
a plain directory and one with the device class's policy, each line PASS,
FAIL or SKIP with what it read; the report goes to standard output and is
added to --out, the file the tester sends back (45-6t-checklist.md §14.137,
46-qcm6490-checklist.md §4.6). Each run reads back the references earlier
runs left and leaves one: run it in each configuration and after reboots.
A file named inline-at-boot in --dir has phone-cryptbench-inline.service
remount the data file system with inlinecrypt at the next boot.
Exit status: 0 when no line is FAIL, 1 when one is, 2 for a wrong flag.
`

// Main is phone-cryptbench.
func Main(args []string, stdout, stderr io.Writer) int {
	return MainEnv(System(), args, stdout, stderr)
}

// MainEnv is phone-cryptbench on e.
func MainEnv(e *Env, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "remount-inline" {
		if len(args) != 2 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		m, err := RemountInline(e, args[1])
		if err != nil {
			fmt.Fprintln(stderr, "phone-cryptbench:", err)
			return 1
		}
		fmt.Fprintln(stdout, "phone-cryptbench:", m)
		return 0
	}
	fs := flag.NewFlagSet("phone-cryptbench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	var o Options
	fs.StringVar(&o.Dir, "dir", "/var/lib/cryptbench", "the run's directory on the data file system")
	size := fs.Int64("size", 256, "MiB written and read in sequence")
	fs.IntVar(&o.Random, "random", 4096, "random 4 KiB writes, then reads, at queue depth 1")
	ref := fs.Int64("ref", 8, "MiB of the reference left for the next run")
	fs.StringVar(&o.Crypt, "crypt", "iv_ino_lblk_64", "the policy's IV flag: the board file's [storage] crypt")
	fs.StringVar(&o.Scratch, "scratch", "", "a device to wipe and measure with inlinecrypt and without: a loop device or the metadata partition, unmounted")
	loop := fs.Int64("loop", 0, "MiB of a loop device on --dir as the scratch device, 0 for none")
	fs.StringVar(&o.ScratchAt, "scratch-at", "/run/cryptbench", "where the scratch device is mounted")
	fs.BoolVar(&o.RemountInline, "remount-inline", false, "remount the data file system with inlinecrypt, until the next boot, and measure again")
	fs.BoolVar(&o.KeepKey, "keep-key", false, "keep the run's key in the data file system, and read the references without evicting them (the UFS reset check)")
	out := fs.String("out", "", "the file the report is added to, - for none (default DIR/report.txt)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "phone-cryptbench: unexpected %q\n", fs.Arg(0))
		fs.Usage()
		return 2
	}
	switch {
	case *size < 1 || *ref < 1 || o.Random < 0 || *loop < 0:
		fmt.Fprintln(stderr, "phone-cryptbench: --size and --ref are at least 1 MiB, --random and --loop not negative")
		return 2
	case o.Scratch != "" && *loop > 0:
		fmt.Fprintln(stderr, "phone-cryptbench: --scratch or --loop, not both")
		return 2
	case *loop > 0 && *loop < 16:
		fmt.Fprintln(stderr, "phone-cryptbench: --loop is at least 16 MiB")
		return 2
	}
	o.Size, o.Ref, o.Loop = *size<<20, *ref<<20, *loop<<20
	if *out == "" {
		*out = filepath.Join(o.Dir, "report.txt")
	}
	if os.Geteuid() != 0 && e.Root == "/" {
		fmt.Fprintln(stderr, "phone-cryptbench: not root: the keys, drop_caches, the mounts and the kernel log need root")
	}
	if e.Log == nil {
		e.Log = stderr
	}
	rep := Run(e, o)
	var b bytes.Buffer
	rep.WriteText(&b)
	if _, err := stdout.Write(b.Bytes()); err != nil {
		fmt.Fprintln(stderr, "phone-cryptbench:", err)
		return 2
	}
	if *out != "-" {
		if err := appendReport(*out, b.Bytes()); err != nil {
			fmt.Fprintln(stderr, "phone-cryptbench:", err)
			return 2
		}
		fmt.Fprintf(stderr, "phone-cryptbench: added to %s: send it back\n", *out)
	}
	if rep.Failed() {
		return 1
	}
	return 0
}

func appendReport(file string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
