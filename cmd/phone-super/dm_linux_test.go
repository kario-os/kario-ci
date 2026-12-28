package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var twoTargets = []target{{0, 8192, "linear", "7:1 6144"}, {8192, 16, "zero", ""}}

// DM_TABLE_LOAD's targets: each spec's next from it, 8-byte aligned, the
// parameters NUL-terminated after the spec.
func TestTableLoad(t *testing.T) {
	b := dmTable(twoTargets)
	if len(b) != 56+48 {
		t.Fatalf("%d bytes", len(b))
	}
	for _, c := range []struct {
		at           int
		start, n     uint64
		next         uint32
		kind, params string
	}{{0, 0, 8192, 56, "linear", "7:1 6144"}, {56, 8192, 16, 48, "zero", ""}} {
		s := b[c.at:]
		if dmLE.Uint64(s) != c.start || dmLE.Uint64(s[8:]) != c.n || dmLE.Uint32(s[20:]) != c.next ||
			string(s[24:40]) != c.kind+strings.Repeat("\x00", 16-len(c.kind)) || string(s[40:41+len(c.params)]) != c.params+"\x00" {
			t.Fatalf("the spec at %d: % x", c.at, s[:48])
		}
	}
	req, err := dmRequest("system_b", b, 2, 0)
	if err != nil || len(req) != 312+len(b) || dmLE.Uint32(req[0:]) != 4 || dmLE.Uint32(req[12:]) != uint32(len(req)) ||
		dmLE.Uint32(req[16:]) != 312 || dmLE.Uint32(req[20:]) != 2 || string(req[48:57]) != "system_b\x00" || string(req[312:]) != string(b) {
		t.Fatalf("the request: %v", err)
	}
	if _, err := dmRequest(strings.Repeat("x", 128), nil, 0, 0); err == nil {
		t.Fatal("a name longer than the kernel's")
	}
}

// DM_TABLE_STATUS's answer: each spec's next from the start of the data.
func TestTableStatus(t *testing.T) {
	answer := func() []byte {
		b, _ := dmRequest("system_b", dmTable(twoTargets), 2, 1024)
		dmLE.PutUint32(b[312+56+20:], 56+48)
		return b
	}
	if got, err := dmTargets(answer()); err != nil || !slices.Equal(got, twoTargets) {
		t.Fatalf("%v, %v", got, err)
	}
	full := answer()
	dmLE.PutUint32(full[28:], flagFull)
	back := answer()
	dmLE.PutUint32(back[312+20:], 0)
	short := answer()[:312+56+20]
	for name, b := range map[string][]byte{"full": full, "a spec going back": back, "a spec past the answer": short, "no header": full[:100]} {
		if _, err := dmTargets(b); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

// The kernel's device mapper over a loop device holding an image from
// phone-lpmake.py, both slots mapped as slot-super maps them: the target
// slot grows, super found from its table, and the device mapper maps what
// the metadata now says. Root only (the CI job runs it with sudo).
func TestDeviceMapper(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root: a loop device and the device mapper")
	}
	for _, tool := range []string{"losetup", "dmsetup", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	if _, err := os.Stat(dmControl); err != nil {
		t.Skip(err)
	}
	run := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), "DM_DISABLE_UDEV=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	base := fmt.Sprintf("kariotest%d", os.Getpid())
	a, b := base+"_a", base+"_b"
	path := superImage(t, "12M", a+":2M", b+":2M")
	raw, _ := os.ReadFile(path)
	for i := mib; i < 3*mib; i++ {
		raw[i] = byte(i % 251)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loop := run("", "losetup", "--find", "--show", path)
	t.Cleanup(func() { _ = exec.Command("losetup", "-d", loop).Run() })
	devRaw, err := os.ReadFile("/sys/class/block/" + strings.TrimPrefix(loop, "/dev/") + "/dev")
	if err != nil {
		t.Fatal(err)
	}
	dev := strings.TrimSpace(string(devRaw))
	for i, name := range []string{a, b} {
		run(lpmake(t, "table", "--slot", "ab"[i:i+1], path, name, dev), "dmsetup", "create", name)
		t.Cleanup(func() { _ = exec.Command("dmsetup", "remove", name).Run() })
	}
	runningWas := run("", "dmsetup", "table", a)

	msg, err := grow([]string{"-size", strconv.Itoa(4 * mib), "/dev/mapper/" + b}, deviceMapper{})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(msg)
	if got := run("", "dmsetup", "table", b); got != fmt.Sprintf("0 8192 linear %s 6144", dev) {
		t.Fatalf("%s: %s", b, got)
	}
	if !strings.Contains(run("", "dmsetup", "info", b), "ACTIVE") {
		t.Fatalf("%s is not active after its reload", b)
	}
	if got := run("", "dmsetup", "table", a); got != runningWas {
		t.Fatalf("the running slot's table: %s", got)
	}
	f, err := os.OpenFile("/dev/mapper/"+b, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if end, _ := f.Seek(0, io.SeekEnd); end != 4*mib {
		t.Fatalf("%s is %d bytes", b, end)
	}
	if _, err := f.WriteAt([]byte("grown"), 3*mib); err != nil {
		t.Fatal(err)
	}
	_ = f.Sync()
	f.Close()
	now, _ := os.ReadFile(path)
	if string(now[6*mib:6*mib+5]) != "grown" {
		t.Fatal("the grown part of the slot is not where the metadata says")
	}
	if string(now[mib:3*mib]) != string(raw[mib:3*mib]) {
		t.Fatal("the running slot's data changed")
	}
	if got := lpmake(t, "dump", "--slot", "b", path); !strings.Contains(got, fmt.Sprintf("partition %s (kario_b, readonly): 8192 sectors at 6144\n", b)) {
		t.Fatalf("slot b's metadata:\n%s", got)
	}
	if got := lpmake(t, "dump", "--slot", "a", path); !strings.Contains(got, fmt.Sprintf("partition %s (kario_b, readonly): 4096 sectors at 6144\n", b)) {
		t.Fatalf("slot a's metadata:\n%s", got)
	}

	if msg, err := grow([]string{"-size", strconv.Itoa(4 * mib), "/dev/mapper/" + b}, deviceMapper{}); err != nil || !strings.HasSuffix(msg, "not resized") {
		t.Fatalf("%q, %v", msg, err)
	}
	if _, err := grow([]string{"-size", strconv.Itoa(6 * mib), "/dev/mapper/" + b}, deviceMapper{}); exitCode(err) != exitNoRoom {
		t.Fatalf("over the group's maximum: %v", err)
	}
	if got := run("", "dmsetup", "table", b); got != fmt.Sprintf("0 8192 linear %s 6144", dev) {
		t.Fatalf("%s after a refusal: %s", b, got)
	}
}
