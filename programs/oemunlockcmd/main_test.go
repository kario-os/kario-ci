package oemunlockcmd

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type phone struct {
	t *testing.T
	p Paths
}

// newPhone: a few of the OnePlus 6T's partitions (abcopycmd's fajita: the
// kernel's name, the GPT's, KiB) in a fake sysfs, each a file of random
// bytes under dev, frp's last byte last.
func newPhone(t *testing.T, last byte) *phone {
	d := t.TempDir()
	ph := &phone{t: t, p: Paths{Sys: filepath.Join(d, "sys"), Dev: filepath.Join(d, "dev")}}
	for _, l := range []string{"sda3 misc 1024", "sda5 keystore 512", "sda6 frp 512", "sda7 op2 64"} {
		var dev, name string
		var kib int64
		fmt.Sscan(l, &dev, &name, &kib)
		ph.add(dev, name, kib)
	}
	ph.write(filepath.Join(ph.p.Sys, "sda", "uevent"), "DEVNAME=sda\nDEVTYPE=disk\n")
	ph.setLast(last)
	return ph
}

func (ph *phone) write(path, s string) {
	ph.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		ph.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		ph.t.Fatal(err)
	}
}

func (ph *phone) add(dev, name string, kib int64) {
	content := make([]byte, kib<<10)
	rand.New(rand.NewSource(int64(len(name)) + kib)).Read(content)
	ph.write(filepath.Join(ph.p.Dev, dev), string(content))
	ph.write(filepath.Join(ph.p.Sys, dev, "uevent"), fmt.Sprintf("MAJOR=8\nDEVNAME=%s\nDEVTYPE=partition\nPARTNAME=%s\n", dev, name))
	ph.write(filepath.Join(ph.p.Sys, dev, "size"), fmt.Sprintf("%d\n", kib*2))
	ph.write(filepath.Join(ph.p.Sys, dev, "ro"), "0\n")
}

func (ph *phone) setLast(b byte) {
	raw := ph.read("sda6")
	raw[len(raw)-1] = b
	ph.write(filepath.Join(ph.p.Dev, "sda6"), string(raw))
}

func (ph *phone) read(dev string) []byte {
	ph.t.Helper()
	raw, err := os.ReadFile(filepath.Join(ph.p.Dev, dev))
	if err != nil {
		ph.t.Fatal(err)
	}
	return raw
}

// disk: every device file's bytes.
func (ph *phone) disk() map[string][]byte {
	out := map[string][]byte{}
	ents, _ := os.ReadDir(ph.p.Dev)
	for _, e := range ents {
		out[e.Name()] = ph.read(e.Name())
	}
	return out
}

func (ph *phone) run(want int, args ...string) string {
	ph.t.Helper()
	var out bytes.Buffer
	if got := Run(args, &out, ph.p); got != want {
		ph.t.Fatalf("phone-oemunlock %v: exit %d, want %d\n%s", args, got, want, out.String())
	}
	return out.String()
}

// unchanged: the disk is what it was, but for frp's last byte, which is to.
func (ph *phone) unchanged(before map[string][]byte, to byte) {
	ph.t.Helper()
	after := ph.disk()
	for dev, raw := range before {
		want := raw
		if dev == "sda6" {
			want = append(append([]byte{}, raw[:len(raw)-1]...), to)
		}
		if !bytes.Equal(after[dev], want) {
			n := 0
			for n < len(want) && n < len(after[dev]) && after[dev][n] == want[n] {
				n++
			}
			ph.t.Fatalf("%s differs at byte %d of %d (last byte %#x, want %#x)", dev, n, len(want), after[dev][len(after[dev])-1], to)
		}
	}
}

func TestSaysWhatTheBootloaderReads(t *testing.T) {
	for b, want := range map[byte]string{0x00: "not allowed", 0x01: "allowed", 0xfe: "not allowed", 0xff: "allowed", 0x81: "allowed"} {
		ph := newPhone(t, b)
		before := ph.disk()
		if out := ph.run(0); out != "phone-oemunlock: "+want+"\n" {
			t.Fatalf("last byte %#x: %q, want %s", b, out, want)
		}
		ph.unchanged(before, b)
	}
}

func TestOnAndOffChangeOnlyThatBit(t *testing.T) {
	ph := newPhone(t, 0xa0)
	before := ph.disk()
	if out := ph.run(0, "on"); out != "phone-oemunlock: allowed\n" {
		t.Fatal(out)
	}
	ph.unchanged(before, 0xa1)
	if out := ph.run(0); out != "phone-oemunlock: allowed\n" {
		t.Fatal(out)
	}
	if out := ph.run(0, "off"); out != "phone-oemunlock: not allowed\n" {
		t.Fatal(out)
	}
	ph.unchanged(before, 0xa0)
}

// Flash is not written for nothing: the bit already holds.
func TestWritesNothingWhenItHolds(t *testing.T) {
	for _, c := range []struct {
		last byte
		arg  string
		say  string
	}{{0x01, "on", "allowed"}, {0x00, "off", "not allowed"}, {0x7f, "on", "allowed"}} {
		ph := newPhone(t, c.last)
		old := time.Now().Add(-time.Hour).Truncate(time.Second)
		frp := filepath.Join(ph.p.Dev, "sda6")
		if err := os.Chtimes(frp, old, old); err != nil {
			t.Fatal(err)
		}
		beforeReadBack = func(string) { t.Errorf("%#x %s: wrote and read back", c.last, c.arg) }
		if out := ph.run(0, c.arg); out != "phone-oemunlock: "+c.say+"\n" {
			t.Fatal(out)
		}
		beforeReadBack = nil
		if fi, err := os.Stat(frp); err != nil || !fi.ModTime().Equal(old) {
			t.Fatalf("%#x %s: frp written (%v %v)", c.last, c.arg, fi.ModTime(), err)
		}
	}
}

func TestNoFrpPartition(t *testing.T) {
	ph := newPhone(t, 0)
	ph.write(filepath.Join(ph.p.Sys, "sda6", "uevent"), "MAJOR=8\nDEVNAME=sda6\nDEVTYPE=partition\nPARTNAME=frp_a\n")
	before := ph.disk()
	for _, args := range [][]string{nil, {"on"}, {"off"}} {
		if out := ph.run(NoFrp, args...); out != "phone-oemunlock: no frp partition\n" {
			t.Fatalf("%v: %s", args, out)
		}
	}
	ph.unchanged(before, 0)
}

func TestRefusesTwoFrpPartitions(t *testing.T) {
	ph := newPhone(t, 0)
	ph.add("sdb9", "frp", 4)
	before := ph.disk()
	for _, args := range [][]string{nil, {"on"}} {
		if out := ph.run(1, args...); out != "phone-oemunlock: more than one partition is named frp (sda6, sdb9); nothing written\n" {
			t.Fatalf("%v: %s", args, out)
		}
	}
	ph.unchanged(before, 0)
}

func TestRefusesAReadOnlyFrp(t *testing.T) {
	ph := newPhone(t, 0)
	ph.write(filepath.Join(ph.p.Sys, "sda6", "ro"), "1\n")
	before := ph.disk()
	if out := ph.run(1, "on"); out != "phone-oemunlock: "+filepath.Join(ph.p.Dev, "sda6")+" (frp) is read-only; nothing written\n" {
		t.Fatal(out)
	}
	if out := ph.run(0); out != "phone-oemunlock: not allowed\n" {
		t.Fatal(out)
	}
	ph.unchanged(before, 0)
}

func TestRefusesWhenFrpWillNotOpen(t *testing.T) {
	ph := newPhone(t, 0)
	if err := os.Remove(filepath.Join(ph.p.Dev, "sda6")); err != nil {
		t.Fatal(err)
	}
	out := ph.run(1, "on")
	if !strings.Contains(out, "sda6: no such file or directory; nothing written") {
		t.Fatal(out)
	}
}

func TestReadBackNotWhatWasWritten(t *testing.T) {
	ph := newPhone(t, 0)
	beforeReadBack = func(path string) {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		end, _ := f.Seek(0, 2)
		if _, err := f.WriteAt([]byte{0}, end-1); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { beforeReadBack = nil }()
	if out := ph.run(1, "on"); out != "phone-oemunlock: "+filepath.Join(ph.p.Dev, "sda6")+" (frp) read back is not what was written\n" {
		t.Fatal(out)
	}
}

func TestUsage(t *testing.T) {
	ph := newPhone(t, 0)
	for _, args := range [][]string{{"yes"}, {"--on"}, {"on", "off"}, {"On"}} {
		if out := ph.run(2, args...); out != "phone-oemunlock: [on|off]\n" {
			t.Fatalf("%v: %s", args, out)
		}
	}
}

// The image has it: kario-system runs it and stage.sh links it.
func TestInstalled(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if !regexp.MustCompile(`for b in [^;]* phone-oemunlock[ ;]`).MatchString(read("scripts/stage.sh")) {
		t.Error("stage.sh does not link phone-oemunlock to kario-system")
	}
	if !regexp.MustCompile(`"phone-oemunlock": +oemunlockcmd\.Main,`).MatchString(read("cmd/kario-system/main.go")) {
		t.Error("kario-system does not run phone-oemunlock")
	}
}
