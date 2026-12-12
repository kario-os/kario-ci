package bootstate

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const slotChoose = "../../yocto/meta-phone/recipes-phone/phone-ota/files/slot-choose"

func devices(t *testing.T, running ...string) {
	t.Helper()
	old := Devices
	Devices = t.TempDir()
	t.Cleanup(func() { Devices = old })
	for _, s := range running {
		_ = os.WriteFile(filepath.Join(Devices, "root_"+s), nil, 0o644)
	}
}

func write(t *testing.T, dir, boot, cp string) {
	t.Helper()
	_ = os.WriteFile(filepath.Join(dir, File), []byte(boot), 0o644)
	_ = os.WriteFile(filepath.Join(dir, Copy), []byte(cp), 0o644)
}

// What the image's scripts write (slot-choose's state_save) is Format's,
// byte for byte, and whole to Parse.
func TestFormatIsWhatTheScriptsWrite(t *testing.T) {
	for _, tool := range []string{"sh", "md5sum", "sed"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	dir := t.TempDir()
	want := State{Slot: "b", Good: "a", Tries: 3, Booted: "a"}
	cmd := exec.Command("sh", "-c", `. "$1"; slot=b good=a tries=3 booted=a; state_save "$2/boot"`, "-", slotChoose, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("state_save: %v\n%s", err, out)
	}
	for _, name := range []string{File, Copy} {
		raw, _ := os.ReadFile(filepath.Join(dir, name))
		if string(raw) != string(Format(want)) {
			t.Fatalf("%s: %q, Format %q", name, raw, Format(want))
		}
		if got, ok := Parse(raw); !ok || got != want {
			t.Fatalf("%s: %+v %v", name, got, ok)
		}
	}
}

func TestParse(t *testing.T) {
	good := string(Format(State{Slot: "b", Good: "a", Tries: 3, Booted: "a"}))
	for _, c := range []struct {
		name, raw string
		want      State
		whole     bool
	}{
		{"whole", good, State{"b", "a", 3, "a"}, true},
		{"older system's", "slot=b\ngood=a\ntries=3\nbooted=a\n", State{"b", "a", 3, "a"}, true},
		{"older, without tries and booted", "slot=b\ngood=b\n", State{"b", "b", 0, "b"}, true},
		{"empty", "", State{}, false},
		{"cut short", good[:len(good)-10], State{"b", "a", 3, "a"}, false},
		{"a value changed", strings.Replace(good, "good=a", "good=b", 1), State{"b", "b", 3, "a"}, false},
		{"md5 empty", "slot=b\ngood=a\ntries=3\nbooted=a\nmd5=\n", State{"b", "a", 3, "a"}, false},
		{"a line twice", strings.Replace(good, "slot=b\n", "slot=b\nslot=b\n", 1), State{"", "a", 3, "a"}, false},
		{"older, garbled", "slot=x\ngood=../etc\ntries=lots\nbooted=b\n", State{Booted: "b"}, false},
	} {
		got, whole := Parse([]byte(c.raw))
		if got != c.want || whole != c.whole {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, whole, c.want, c.whole)
		}
	}
}

func TestReadsTheCopyOfAnEmptyState(t *testing.T) {
	devices(t)
	dir := t.TempDir()
	if _, _, err := Read(dir); !os.IsNotExist(err) {
		t.Fatalf("no state: %v", err)
	}
	want := State{Slot: "a", Good: "b", Tries: 3, Booted: "b"}
	write(t, dir, "", string(Format(want)))
	if got, why, err := Read(dir); err != nil || got != want || !strings.HasSuffix(why, "boot is damaged: read its copy") {
		t.Fatalf("%+v %q %v", got, why, err)
	}
	_ = os.Remove(filepath.Join(dir, File))
	if got, why, err := Read(dir); err != nil || got != want || !strings.HasSuffix(why, "boot is missing: read its copy") {
		t.Fatalf("%+v %q %v", got, why, err)
	}
	// boot whole, the copy damaged: boot, said nothing of.
	write(t, dir, string(Format(want)), "slot=a\ngo")
	if got, why, err := Read(dir); err != nil || got != want || why != "" {
		t.Fatalf("%+v %q %v", got, why, err)
	}
	// An older system wrote boot after the copy (an A/B disk back on it):
	// boot, not the copy it left.
	write(t, dir, "slot=a\ngood=a\ntries=0\nbooted=b\n", string(Format(want)))
	if got, why, _ := Read(dir); got != (State{"a", "a", 0, "b"}) || why != "" {
		t.Fatalf("%+v %q", got, why)
	}
}

// An older system wrote boot alone after the copy (an A/B disk back on it),
// and boot was damaged then: the copy is read all the same and said to be
// older. In the same second, as state_save writes both, it is not.
func TestReadsACopyOlderThanTheFile(t *testing.T) {
	devices(t)
	dir := t.TempDir()
	want := State{Slot: "a", Good: "a", Tries: 0, Booted: "a"}
	write(t, dir, "slot=b\ngo", string(Format(want)))
	sec := time.Unix(time.Now().Unix(), 0)
	stamp := func(name string, at time.Time) {
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	stamp(Copy, sec.Add(-time.Minute))
	stamp(File, sec)
	older := filepath.Join(dir, File) + " is damaged: read its copy, which is older (an older system wrote boot alone since)"
	if got, why, err := Read(dir); err != nil || got != want || why != older {
		t.Fatalf("%+v %q %v", got, why, err)
	}
	stamp(Copy, sec)
	stamp(File, sec.Add(500*time.Millisecond))
	if got, why, err := Read(dir); err != nil || got != want || why != filepath.Join(dir, File)+" is damaged: read its copy" {
		t.Fatalf("%+v %q %v", got, why, err)
	}
}

func TestBothDamagedTheSlotRunning(t *testing.T) {
	devices(t)
	dir := t.TempDir()
	write(t, dir, "slot=\x00\x00\ngood=?\ntries=2\nbooted=b\nmd5=0123\n", "slot=a\ngo")
	got, why, err := Read(dir)
	if err != nil || got != (State{Booted: "b"}) || !strings.Contains(why, "slot b running, as a booted= line says") {
		t.Fatalf("%+v %q %v", got, why, err)
	}
	devices(t, "a")
	if got, why, _ := Read(dir); got != (State{Booted: "a"}) || !strings.Contains(why, "slot a running, its dm-verity device open") {
		t.Fatalf("%+v %q", got, why)
	}
	devices(t)
	write(t, dir, "", "\x00\x00\x00")
	if got, why, _ := Read(dir); got != (State{}) || !strings.Contains(why, "no slot is known to run") {
		t.Fatalf("%+v %q", got, why)
	}
}

// Older Shells read the boot state with these (shell/update.go's slotLine,
// updatereport.go's bootKV): each finds in Format's file what it found in
// an older system's.
func TestOlderReadersReadFormat(t *testing.T) {
	slotLine := regexp.MustCompile(`^(slot|good|booted)=([ab])$`)
	bootKV := regexp.MustCompile(`(?m)^(good|booted)=([ab])$`)
	for _, s := range []State{{"b", "a", 3, "a"}, {"b", "b", 0, "b"}, {"a", "b", 2, "a"}} {
		older := "slot=" + s.Slot + "\ngood=" + s.Good + "\ntries=" + string(rune('0'+s.Tries)) + "\nbooted=" + s.Booted + "\n"
		read := func(raw string) (lines, kv map[string]string) {
			lines, kv = map[string]string{}, map[string]string{}
			for _, l := range strings.Split(raw, "\n") {
				if m := slotLine.FindStringSubmatch(l); m != nil {
					lines[m[1]] = m[2]
				}
			}
			for _, m := range bootKV.FindAllStringSubmatch(raw, -1) {
				kv[m[1]] = m[2]
			}
			return lines, kv
		}
		l1, k1 := read(older)
		l2, k2 := read(string(Format(s)))
		if len(l1) != 3 || len(k1) != 2 || !equal(l1, l2) || !equal(k1, k2) || !strings.HasPrefix(string(Format(s)), older) {
			t.Fatalf("%+v: older %v %v, now %v %v", s, l1, k1, l2, k2)
		}
	}
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// What phone-initramfs records of a fallback (slot-choose's fell_back) is
// what ReadFallback reads; a record cut short or garbled is none.
func TestReadFallback(t *testing.T) {
	for _, tool := range []string{"sh", "md5sum", "sed"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	dir := t.TempDir()
	id := "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	_ = os.WriteFile(filepath.Join(dir, "boot_id"), []byte(id+"\n"), 0o644)
	cmd := exec.Command("sh", "-c", `. "$1"; slot=a good=a tries=0 booted=a; fell_back "$2" a b`, "-", slotChoose, dir)
	cmd.Env = append(os.Environ(), "PHONE_BOOT_ID="+filepath.Join(dir, "boot_id"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fell_back: %v\n%s", err, out)
	}
	if f, ok := ReadFallback(dir); !ok || f != (Fallback{From: "a", To: "b", Boot: id}) {
		t.Fatalf("read %+v %v", f, ok)
	}
	if s, why, err := Read(dir); err != nil || why != "" || s != (State{Slot: "b", Good: "b", Booted: "b"}) {
		t.Fatalf("the state after the fallback: %+v %q %v", s, why, err)
	}
	for _, raw := range []string{"", "from=a\nto=b\n", "from=a\nto=a\nboot=" + id + "\n", "from=a\nto=c\nboot=" + id + "\n",
		"from=a\nto=b\nboot=$(reboot)\n"} {
		_ = os.WriteFile(filepath.Join(dir, FallbackFile), []byte(raw), 0o644)
		if f, ok := ReadFallback(dir); ok {
			t.Errorf("%q read as %+v", raw, f)
		}
	}
	if _, ok := ReadFallback(t.TempDir()); ok {
		t.Error("read a fallback where there is none")
	}
}

const slotAbl = "../../yocto/meta-phone/recipes-phone/phone-ota/files/slot-abl"

// What phone-initramfs records of its data check (slot-abl's data_told)
// is what ReadDataCheck reads, with how many went into lost+found (-1 in
// a record from before it was counted); a check that changed nothing
// records nothing, and a record cut short or garbled is none.
func TestReadDataCheck(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	id := "0b6f1c2e-5d3a-4f7e-9a1b-2c3d4e5f6a7b"
	_ = os.WriteFile(filepath.Join(dir, "boot_id"), []byte(id+"\n"), 0o644)
	told := func(checked string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", `log() { :; }; . "$1"; checked=$3; lost=$4; data_told "$2"`, "-", slotAbl, dir, checked, "3")
		cmd.Env = append(os.Environ(), "PHONE_BOOT_ID="+filepath.Join(dir, "boot_id"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("data_told: %v\n%s", err, out)
		}
	}
	told("")
	if d, ok := ReadDataCheck(dir); ok {
		t.Fatalf("nothing changed, read %+v", d)
	}
	for _, r := range []string{Repaired, Unrepaired} {
		told(r)
		if d, ok := ReadDataCheck(dir); !ok || d != (DataCheck{Result: r, Boot: id, Lost: 3}) {
			t.Fatalf("read %+v %v", d, ok)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, DataCheckFile), []byte("result=repaired\nboot="+id+"\n"), 0o644)
	if d, ok := ReadDataCheck(dir); !ok || d != (DataCheck{Result: Repaired, Boot: id, Lost: -1}) {
		t.Fatalf("an older record read as %+v %v", d, ok)
	}
	for _, raw := range []string{"", "result=repaired\n", "boot=" + id + "\n", "result=fixed\nboot=" + id + "\n",
		"result=repaired\nboot=$(reboot)\n"} {
		_ = os.WriteFile(filepath.Join(dir, DataCheckFile), []byte(raw), 0o644)
		if d, ok := ReadDataCheck(dir); ok {
			t.Errorf("%q read as %+v", raw, d)
		}
	}
}
