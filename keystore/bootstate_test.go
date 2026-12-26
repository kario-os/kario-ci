package keystore

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

const testDigest = "9f2c6b0e5d4a3c2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a99887766554433"

// What the bootloaders write: U-Boot's kario_boot (yocto/qemu-uboot.py's
// good boot), the 6T's ABL (yocto/qemu-userdata.sh), and words a
// bootloader does not write.
func TestParseCmdline(t *testing.T) {
	digest := testDigest[:64]
	long := strings.Repeat("ab", 64)
	for _, c := range []struct {
		name, cmdline string
		colour, state string
		odd           bool
	}{
		{"none (the developer machine)", "BOOT_IMAGE=(hd0,msdos1)/vmlinuz root=/dev/mapper/rl-root ro quiet", "", BootState, false},
		{"empty", "", "", BootState, false},
		{"U-Boot, green", "console=ttyAMA0 androidboot.slot_suffix=_a androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + digest + "\n",
			"green", BootGreen + BootVBMeta + digest, false},
		{"a SHA-512 digest, upper case", "androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + strings.ToUpper(long),
			"green", BootGreen + BootVBMeta + long, false},
		{"yellow", "androidboot.verifiedbootstate=yellow androidboot.vbmeta.digest=" + digest, "yellow", BootYellow + BootVBMeta + digest, false},
		{"red, no digest", "androidboot.verifiedbootstate=red", "red", BootRed, false},
		{"the 6T's ABL, orange", "root=PARTLABEL=userdata androidboot.verifiedbootstate=orange androidboot.keymaster=1 androidboot.serialno=0123456789abcdef",
			"orange", BootUnlocked, false},
		{"orange with a digest", "androidboot.verifiedbootstate=orange androidboot.vbmeta.digest=" + digest, "orange", BootUnlocked, false},
		{"no colour", "androidboot.verifiedbootstate=purple", "red", BootRed, true},
		{"no value", "androidboot.verifiedbootstate=", "red", BootRed, true},
		{"the boot image's green before the bootloader's orange", "androidboot.verifiedbootstate=green androidboot.verifiedbootstate=orange", "orange", BootUnlocked, true},
		{"orange before green", "androidboot.verifiedbootstate=orange androidboot.verifiedbootstate=green", "orange", BootUnlocked, true},
		{"green and yellow", "androidboot.verifiedbootstate=green androidboot.verifiedbootstate=yellow", "yellow", BootYellow, true},
		{"the same twice", "androidboot.verifiedbootstate=green androidboot.verifiedbootstate=green", "green", BootGreen, false},
		{"a digest alone", "androidboot.vbmeta.digest=" + digest, "", BootState, true},
		{"two digests", "androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + digest + " androidboot.vbmeta.digest=" + long, "green", BootGreen, true},
		{"one digest twice", "androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + digest + " androidboot.vbmeta.digest=" + digest,
			"green", BootGreen + BootVBMeta + digest, false},
		{"a short digest", "androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + digest[:63], "green", BootGreen, true},
		{"a digest with more in it", "androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + digest[:56] + "|dev=0|a", "green", BootGreen, true},
		{"not the word", "xandroidboot.verifiedbootstate=green androidboot.verifiedbootstate.x=green", "", BootState, false},
	} {
		b := ParseCmdline(c.cmdline)
		if b.Colour != c.colour || b.State() != c.state || (len(b.Odd) > 0) != c.odd {
			t.Errorf("%s: %+v, state %q; want %q, %q, odd %v", c.name, b, b.State(), c.colour, c.state, c.odd)
		}
	}
}

func TestParseBoot(t *testing.T) {
	for boot, want := range map[string][2]string{
		BootGreen + BootVBMeta + testDigest[:64]: {BootGreen, testDigest[:64]},
		BootYellow:                               {BootYellow, ""},
		BootUnlocked:                             {BootUnlocked, ""},
		BootState:                                {BootState, ""},
	} {
		if state, vbmeta := ParseBoot(boot); state != want[0] || vbmeta != want[1] {
			t.Errorf("ParseBoot(%q) = %q, %q", boot, state, vbmeta)
		}
	}
}

// keystored reads /proc/cmdline; none (the Shell's own services) is no
// boot state, one that cannot be read is not verified.
func TestReadCmdline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cmdline")
	if err := os.WriteFile(path, []byte("console=ttyAMA0 androidboot.verifiedbootstate=green\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := ReadCmdline(path); b.State() != BootGreen {
		t.Errorf("%s: %+v", path, b)
	}
	if b := ReadCmdline(""); b.State() != BootState || b.Odd != nil {
		t.Errorf("no command line: %+v", b)
	}
	if b := ReadCmdline(path + ".gone"); b.State() != BootRed || len(b.Odd) != 1 {
		t.Errorf("a command line that cannot be read: %+v", b)
	}
}

// The bootloader's colour and digest are in what the device key signs.
func TestAttestTheBootloadersState(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	for _, c := range []struct{ cmdline, boot string }{
		{"", BootState},
		{"androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + testDigest[:64], BootGreen + BootVBMeta + testDigest[:64]},
		{"androidboot.verifiedbootstate=yellow", BootYellow},
		{"androidboot.verifiedbootstate=red", BootRed},
	} {
		if unlocked, err := s.SetBoot(ParseCmdline(c.cmdline)); unlocked || err != nil {
			t.Fatalf("%q: unlocked %v, %v", c.cmdline, unlocked, err)
		}
		for _, alg := range []string{"", AlgSM2, AlgP256} {
			a, err := s.AttestEnv("com.example.a", "n", alg, false, false)
			if err != nil || a.Boot != c.boot || VerifyAttestation(root, a, "com.example.a", "n") != nil {
				t.Fatalf("%q (%q): boot %q, %v", c.cmdline, alg, a.Boot, err)
			}
			for _, edit := range []string{BootGreen, BootGreen + BootVBMeta + testDigest[1:65], BootState} {
				if edit == a.Boot {
					continue
				}
				forged := *a
				forged.Boot = edit
				if VerifyAttestation(root, &forged, "com.example.a", "n") == nil {
					t.Fatalf("%q (%q): edited to %q, it verified", c.cmdline, alg, edit)
				}
			}
		}
	}
	if s.Unlocked() || s.EverUnlocked() {
		t.Fatal("a locked bootloader unlocked the device")
	}
}

// The bootloader saying unlocked (orange) is Settings' unlock: app keys
// erased once, the device unlocked and recorded as ever unlocked, and it
// cannot be locked again from the system; the bootloader locked again
// (which wipes the data, the unlock flag with it) boots verified, and the
// record stays.
func TestTheBootloaderUnlocks(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	k1, _ := s.Sign("com.example.a", "k", "", "x")
	p1, _ := s.PushKey("com.example.a")
	orange := ParseCmdline("androidboot.verifiedbootstate=orange androidboot.vbmeta.digest=" + testDigest[:64])
	if unlocked, err := s.SetBoot(orange); !unlocked || err != nil {
		t.Fatalf("orange: unlocked %v, %v", unlocked, err)
	}
	if k2, _ := s.Sign("com.example.a", "k", "", "x"); k2.AppPub == k1.AppPub {
		t.Fatal("an app key survived the bootloader's unlock")
	}
	if p2, _ := s.PushKey("com.example.a"); p2 == p1 {
		t.Fatal("a push key survived the bootloader's unlock")
	}
	a, _ := s.AttestEnv("com.example.a", "n", "", false, false)
	if a.Boot != BootUnlocked || !a.Signals.EverUnlocked || VerifyAttestation(root, a, "com.example.a", "n") != nil {
		t.Fatalf("orange: boot %q, signals %+v", a.Boot, a.Signals)
	}
	for _, p := range []string{UnlockedPath(dir), EverUnlockedPath(dir)} {
		if raw, err := os.ReadFile(p); err != nil || !strings.Contains(string(raw), "by the bootloader") {
			t.Fatalf("%s: %q %v", p, raw, err)
		}
	}
	if err := s.SetUnlocked(false); !errors.Is(err, ErrBootloaderUnlocked) || !s.Unlocked() {
		t.Fatalf("locked from the system while the bootloader is unlocked: %v, unlocked %v", err, s.Unlocked())
	}

	// keystored started again in the same boot: no second erasure.
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	k3, _ := again.Sign("com.example.a", "k", "", "x")
	if unlocked, err := again.SetBoot(orange); unlocked || err != nil {
		t.Fatalf("orange again: unlocked %v, %v", unlocked, err)
	}
	if k4, _ := again.Sign("com.example.a", "k", "", "x"); k4.AppPub != k3.AppPub {
		t.Fatal("app keys erased again at a restart")
	}

	// The bootloader locked again: the wipe took the flag, not the record.
	if err := os.Remove(UnlockedPath(dir)); err != nil {
		t.Fatal(err)
	}
	relocked, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := relocked.SetBoot(ParseCmdline("androidboot.verifiedbootstate=green")); err != nil {
		t.Fatal(err)
	}
	a, _ = relocked.AttestEnv("com.example.a", "n", "", false, false)
	if a.Boot != BootGreen || !a.Signals.EverUnlocked {
		t.Fatalf("relocked: boot %q, signals %+v", a.Boot, a.Signals)
	}
	if v := Judge(root, a, "com.example.a", "n"); v.Integrity != IntegrityBasic || !slices.Equal(v.Reasons, []string{ReasonEverUnlocked}) {
		t.Fatalf("relocked: %+v", v)
	}
}

// A device unlocked in Settings before the record existed, then seen
// orange: the record is written, its keys stay (it was unlocked already).
func TestTheBootloaderUnlocksAnUnlockedDevice(t *testing.T) {
	s, dir := open(t)
	if err := os.MkdirAll(filepath.Dir(UnlockedPath(dir)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(UnlockedPath(dir), []byte("unlocked by the owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k1, _ := s.Sign("com.example.a", "k", "", "x")
	if unlocked, err := s.SetBoot(ParseCmdline("androidboot.verifiedbootstate=orange")); unlocked || err != nil {
		t.Fatalf("unlocked %v, %v", unlocked, err)
	}
	if _, err := os.Stat(EverUnlockedPath(dir)); err != nil {
		t.Fatalf("no record: %v", err)
	}
	if k2, _ := s.Sign("com.example.a", "k", "", "x"); k2.AppPub != k1.AppPub {
		t.Fatal("the keys of a device unlocked already were erased")
	}
}

// Judge on the bootloader's states: only green (and the simulated state of
// the emulator and developer machines) labels a device.
func TestJudgeTheBootloadersState(t *testing.T) {
	s, dir := open(t)
	root, _ := LoadRootPub(RootPubPath(dir))
	const app = "com.example.bank"
	for _, c := range []struct {
		cmdline string
		want    Integrity
		reasons []string
	}{
		{"", IntegrityDevice, nil},
		{"androidboot.verifiedbootstate=green androidboot.vbmeta.digest=" + testDigest[:64], IntegrityDevice, nil},
		{"androidboot.verifiedbootstate=yellow androidboot.vbmeta.digest=" + testDigest[:64], IntegrityBasic, []string{ReasonSelfSigned}},
		{"androidboot.verifiedbootstate=red", IntegrityBasic, []string{ReasonNotVerified}},
	} {
		if _, err := s.SetBoot(ParseCmdline(c.cmdline)); err != nil {
			t.Fatal(err)
		}
		a, _ := s.AttestEnv(app, "n", "", false, false)
		if v := Judge(root, a, app, "n"); v.Integrity != c.want || !slices.Equal(v.Reasons, c.reasons) {
			t.Errorf("%q: %+v, want %s %v", c.cmdline, v, c.want, c.reasons)
		}
	}

	// A state of a later system, signed: not taken for verified.
	if _, err := s.SetBoot(Bootloader{}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Attest(app, "later", "")
	a.Boot = "verified-boot:violet"
	a.Sig = b64.EncodeToString(ed25519.Sign(deviceKey(s), AttestMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot)))
	sigs := ui.AttestSignals{Level: ui.PlatformLevel}
	a.Signals, a.SigSignals = &sigs, b64.EncodeToString(ed25519.Sign(deviceKey(s), AttestSignalsMsg(a.DeviceID, a.AppID, a.Nonce, a.Boot, sigs)))
	if v := Judge(root, a, app, "later"); v.Integrity != IntegrityBasic || !slices.Equal(v.Reasons, []string{ReasonNotVerified}) {
		t.Errorf("a later state: %+v", v)
	}
}
