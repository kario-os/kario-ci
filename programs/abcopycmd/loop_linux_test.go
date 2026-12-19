//go:build linux

package abcopycmd

import (
	"bytes"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// On a loop device with a GPT sgdisk writes: the partitions by the names the
// kernel reads from it, a partition another holds (O_EXCL), the copy read
// back from the device.
func TestLoopDevice(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("loop devices need root")
	}
	for _, tool := range []string{"losetup", "sgdisk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not found")
		}
	}
	dir := t.TempDir()
	img := filepath.Join(dir, "disk.img")
	if err := os.WriteFile(img, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(img, 8<<20); err != nil {
		t.Fatal(err)
	}
	names := []string{"xbl_a", "xbl_b", "tz_a", "tz_b", "boot_a", "boot_b", "modemst1"}
	args := []string{"-o"}
	for i, n := range names {
		size := "+256K"
		if strings.HasPrefix(n, "xbl") {
			size = "+512K"
		}
		args = append(args, "-n", strconv.Itoa(i+1)+":0:"+size, "-c", strconv.Itoa(i+1)+":"+n)
	}
	if out, err := exec.Command("sgdisk", append(args, img)...).CombinedOutput(); err != nil {
		t.Fatalf("sgdisk: %v\n%s", err, out)
	}
	out, err := exec.Command("losetup", "-f", "-P", "--show", img).Output()
	if err != nil {
		t.Skipf("losetup: %v", err)
	}
	loop := filepath.Base(strings.TrimSpace(string(out)))
	t.Cleanup(func() { _ = exec.Command("losetup", "-d", "/dev/"+loop).Run() })
	node := func(i int) string { return "/dev/" + loop + "p" + strconv.Itoa(i) }
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := os.Stat(node(len(names))); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s", node(len(names)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	fill := func(i int, seed int64) []byte {
		f, err := os.OpenFile(node(i), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		n, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			t.Fatal(err)
		}
		content := make([]byte, n)
		rand.New(rand.NewSource(seed)).Read(content)
		if _, err := f.WriteAt(content, 0); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(); err != nil {
			t.Fatal(err)
		}
		return content
	}
	xbl := fill(1, 1)
	fill(2, 2)
	fill(3, 3)
	fill(4, 3)
	fill(5, 5)
	boot := fill(6, 6)
	abslot := filepath.Join(dir, "phone-abslot")
	if err := os.WriteFile(abslot, []byte("#!/bin/sh\ncase $1 in slots) echo slot=a; echo booted=a ;; get-state) echo good ;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := Paths{Sys: "/sys/class/block", Dev: "/dev", Disk: loop, State: dir, BootID: "/proc/sys/kernel/random/boot_id",
		Abslot: abslot, Busctl: filepath.Join(dir, "none", "busctl")}
	var buf bytes.Buffer
	if code := run(nil, &buf, p); code != 0 ||
		row(buf.String(), "xbl") != "xbl 512 KiB "+loop+"p1 to "+loop+"p2 differs" ||
		row(buf.String(), "tz") != "tz 256 KiB "+loop+"p3 to "+loop+"p4 the same" ||
		!strings.Contains(buf.String(), "not copied, each slot's system writes them: boot\n") {
		t.Fatalf("dry run: exit %d\n%s", code, buf.String())
	}
	held, err := os.OpenFile(node(2), os.O_RDONLY|os.O_EXCL, 0)
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	code := run([]string{"--write"}, &buf, p)
	held.Close()
	if code != 1 || !strings.Contains(buf.String(), "refused, nothing written: xbl_b: open "+node(2)+": device or resource busy") {
		t.Fatalf("xbl_b held: exit %d\n%s", code, buf.String())
	}
	buf.Reset()
	if code := run([]string{"--write"}, &buf, p); code != 0 || !strings.Contains(buf.String(), ": 1 copied, 1 the same already\n") {
		t.Fatalf("write: exit %d\n%s", code, buf.String())
	}
	for i, want := range map[int][]byte{2: xbl, 6: boot} {
		got, err := os.ReadFile(node(i))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is not what it should be", node(i))
		}
	}
}
