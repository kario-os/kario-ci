package main

import (
	"crypto/md5"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	raucBoot = "../../yocto/meta-phone/recipes-phone/phone-ota/files/rauc-boot"
	slotInit = "../../yocto/meta-phone/recipes-phone/phone-ota/files/slot-init"
)

// cutPATH is busybox's PATH with a sync and an mv that stand in for a power
// cut in state: sync takes what state holds as what is on the disk, and mv
// notes each file renamed in state whose content the last sync did not
// see. Its name can reach the disk before its data does (ext4's delayed
// allocation leaves such a file empty), so after a power cut the name is
// there with half its file. torn is the names renamed so.
func cutPATH(t *testing.T, state string) (bin string, torn func() []string) {
	t.Helper()
	for _, tool := range []string{"sh", "cmp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	bin = busybox(t)
	tools := map[string]string{}
	for _, tool := range []string{"mv", "cp", "rm", "cmp"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skip("no " + tool)
		}
		tools[tool] = p
	}
	disk, log := filepath.Join(t.TempDir(), "disk"), filepath.Join(t.TempDir(), "torn")
	stand := map[string]string{
		"sync": tools["rm"] + " -rf '" + disk + "' && " + tools["cp"] + " -a '" + state + "' '" + disk + "'\n",
		"mv": "case \"$1\" in '" + state + "'/*) " + tools["cmp"] + " -s \"$1\" '" + disk + "'/\"${1#'" + state + "'/}\" || echo \"${2##*/}\" >> '" + log + "' ;; esac\n" +
			"exec " + tools["mv"] + " \"$@\"\n",
	}
	for name, body := range stand {
		_ = os.Remove(filepath.Join(bin, name))
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bin, func() []string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.Fields(string(b))
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// whole is a boot state as slot-choose's state_save writes it.
func whole(lines string) string {
	return fmt.Sprintf("%smd5=%x\n", lines, md5.Sum([]byte(lines)))
}

// The A/B boot state is written at every boot and by RAUC's backend: each
// time the new file reaches the disk before its name, so a power cut never
// leaves an empty boot state, and its copy with it.
func TestBootStateWholeBeforeItsRename(t *testing.T) {
	state := t.TempDir()
	bin, torn := cutPATH(t, state)
	boot := filepath.Join(state, "boot")
	_ = os.WriteFile(boot, []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644)
	run := func(env []string, args ...string) string {
		t.Helper()
		cmd := exec.Command("sh", args...)
		cmd.Env = append(append(os.Environ(), "PATH="+bin, "PHONE_SLOT_DEVICES="+t.TempDir()), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	written := func(what, lines string) {
		t.Helper()
		if got := read(t, boot); got != whole(lines) {
			t.Fatalf("after %s: %q", what, got)
		}
		if got := read(t, boot+".bak"); got != whole(lines) {
			t.Fatalf("after %s, the copy: %q", what, got)
		}
	}

	if out := run(nil, "-c", `. "$1"; choose "$2"`, "-", slotChoose, state); out != "b\n" {
		t.Fatalf("choose: %q", out)
	}
	written("choose", "slot=b\ngood=a\ntries=2\nbooted=b\n")
	if n := torn(); len(n) > 0 {
		t.Fatalf("slot-choose renamed %v before it was synced", n)
	}

	env := []string{"PHONE_SLOTS=" + state, "PHONE_SLOT_CHOOSE=" + slotChoose}
	run(env, raucBoot, "set-state", "b", "good")
	written("set-state", "slot=b\ngood=b\ntries=0\nbooted=b\n")
	run(env, raucBoot, "set-primary", "a")
	written("set-primary", "slot=a\ngood=b\ntries=3\nbooted=b\n")
	if n := torn(); len(n) > 0 {
		t.Fatalf("rauc-boot renamed %v before it was synced", n)
	}

	// Where the bootloader keeps the slot, the initramfs keeps the running
	// slot's descriptor and the boot state phone-abslot reads out.
	text := read(t, slotInit)
	at := strings.Index(text, "\nkeep_booted() {\n")
	if at < 0 {
		t.Fatal("slot-init has no keep_booted")
	}
	fn := text[at : at+strings.Index(text[at:], "\n}\n")+3]
	etc := t.TempDir()
	_ = os.WriteFile(filepath.Join(etc, "rootfs.verity"), []byte("this build's descriptor"), 0o644)
	_ = os.WriteFile(filepath.Join(etc, "rootfs.verity.sig"), []byte("its signature"), 0o644)
	_ = os.WriteFile(filepath.Join(bin, "phone-abslot"), []byte("#!/bin/sh\nprintf 'slot=%s\\ngood=%s\\ntries=0\\nbooted=%s\\n' \"$2\" \"$2\" \"$2\"\n"), 0o755)
	fn = strings.NewReplacer("/etc/phone/", etc+"/", "/dev/kmsg", filepath.Join(etc, "kmsg")).Replace(fn)
	if out := run(nil, "-c", `. "$2"; slotctl=phone-abslot; log() { echo "log: $*"; }`+fn+`keep_booted "$1" b`, "-", state, slotChoose); out != "" {
		t.Fatalf("keep_booted: %s", out)
	}
	if read(t, filepath.Join(state, "rootfs_b.verity")) != "this build's descriptor" || read(t, filepath.Join(state, "rootfs_b.verity.sig")) != "its signature" {
		t.Fatal("keep_booted did not keep the descriptor")
	}
	written("keep_booted", "slot=b\ngood=b\ntries=0\nbooted=b\n")
	if n := torn(); len(n) > 0 {
		t.Fatalf("slot-init renamed %v before it was synced", n)
	}
}

// The delta hook rebuilds the other slot from the running one's dm-verity
// device: running b, it reads that from the boot state's copy when the
// storage damaged boot, and from the device open when it damaged both.
// Before the copy an empty boot read as slot a running, and the hook
// refused to write a.
func TestDeltaHookFindsTheSlotRunningInADamagedState(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	for _, c := range []struct{ name, boot, copy string }{
		{"boot empty", "", whole("slot=b\ngood=b\ntries=0\nbooted=b\n")},
		{"both damaged", "slot=b\ngood=b\ntries=0\nbooted=a\nmd5=0\n", "slot=b\ngo"},
	} {
		state, bundle, dev := t.TempDir(), t.TempDir(), t.TempDir()
		_ = os.WriteFile(filepath.Join(state, "boot"), []byte(c.boot), 0o644)
		_ = os.WriteFile(filepath.Join(state, "boot.bak"), []byte(c.copy), 0o644)
		_ = os.WriteFile(filepath.Join(bundle, "phone-image.ext4.verity.desc"), []byte("desc"), 0o644)
		_ = os.WriteFile(filepath.Join(bundle, "phone-image.ext4.verity.desc.sig"), []byte("sig"), 0o644)
		_ = os.WriteFile(filepath.Join(dev, "root_b"), []byte("the running slot"), 0o644)
		applier := filepath.Join(t.TempDir(), "phone-ota-delta")
		_ = os.WriteFile(applier, []byte("#!/bin/sh\ncase $1 in can-apply) echo 1 ;; apply) echo \"applied $*\" ;; *) exit 2 ;; esac\n"), 0o755)
		cmd := exec.Command("sh", hook, "slot-install")
		cmd.Env = append(os.Environ(), "PATH="+busybox(t), "RAUC_SLOT_CLASS=rootfs", "RAUC_SLOT_BOOTNAME=a", "RAUC_BUNDLE_MOUNT_POINT="+bundle,
			"RAUC_SLOT_DEVICE="+filepath.Join(dev, "rootfs_a"), "RAUC_IMAGE_NAME="+filepath.Join(bundle, "rootfs.kdelta"),
			"PHONE_SLOTS="+state, "PHONE_SLOT_CHOOSE="+slotChoose, "PHONE_SLOT_DEVICES="+dev, "PHONE_OTA_DELTA="+applier,
			"PHONE_OTA_DELTA_LOG="+filepath.Join(dev, "ota-delta.log"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, out)
		}
		if !strings.Contains(string(out), "--source "+filepath.Join(dev, "root_b")+" ") {
			t.Fatalf("%s: not applied from slot b's device:\n%s", c.name, out)
		}
		if read(t, filepath.Join(state, "rootfs_a.verity")) != "desc" {
			t.Fatalf("%s: slot a's descriptor did not come in", c.name)
		}
	}
}

// A full bundle's hook and an incremental one's put the slot's vbmeta image
// and its descriptor in place each synced before its rename: a power cut
// after a rename never leaves a descriptor that does not read, nor a
// descriptor whose vbmeta image is half there.
func TestHooksWholeBeforeTheirRenames(t *testing.T) {
	state, bundle, dev := t.TempDir(), t.TempDir(), t.TempDir()
	bin, torn := cutPATH(t, state)
	_ = os.WriteFile(filepath.Join(state, "boot"), []byte("slot=a\ngood=a\ntries=0\nbooted=a\n"), 0o644)
	_ = os.WriteFile(filepath.Join(state, "rootfs_a.verity"), []byte("the running slot's"), 0o644)
	_ = os.WriteFile(filepath.Join(bundle, "phone-image.ext4.verity.desc"), []byte("desc"), 0o644)
	_ = os.WriteFile(filepath.Join(bundle, "phone-image.ext4.verity.desc.sig"), []byte("sig"), 0o644)
	_ = os.WriteFile(filepath.Join(bundle, "phone-image.vbmeta"), []byte("vbmeta"), 0o644)
	_ = os.WriteFile(filepath.Join(dev, "root_a"), []byte("the running slot"), 0o644)
	applier := filepath.Join(t.TempDir(), "phone-ota-delta")
	_ = os.WriteFile(applier, []byte("#!/bin/sh\ncase $1 in can-apply) echo 1 ;; apply) echo applied ;; *) exit 2 ;; esac\n"), 0o755)
	env := append(os.Environ(), "PATH="+bin, "RAUC_SLOT_CLASS=rootfs", "RAUC_SLOT_BOOTNAME=b", "RAUC_BUNDLE_MOUNT_POINT="+bundle,
		"RAUC_SLOT_DEVICE="+filepath.Join(dev, "rootfs_b"), "RAUC_IMAGE_NAME="+filepath.Join(bundle, "rootfs.kdelta"),
		"PHONE_SLOTS="+state, "PHONE_SLOT_CHOOSE="+slotChoose, "PHONE_SLOT_DEVICES="+dev, "PHONE_OTA_DELTA="+applier,
		"PHONE_OTA_DELTA_LOG="+filepath.Join(dev, "ota-delta.log"))
	for _, c := range [][]string{{verityHook, "slot-pre-install"}, {verityHook, "slot-post-install"}, {hook, "slot-install"}} {
		cmd := exec.Command("sh", c...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", c, err, out)
		}
		for f, want := range map[string]string{"rootfs_b.verity": "desc", "rootfs_b.verity.sig": "sig", "vbmeta_b.img": "vbmeta"} {
			if got, _ := os.ReadFile(filepath.Join(state, f)); c[1] != "slot-pre-install" && string(got) != want {
				t.Fatalf("%s: %s is %q", c[0], f, got)
			}
		}
		if n := torn(); len(n) > 0 {
			t.Fatalf("%s %s renamed %v before it was synced", filepath.Base(c[0]), c[1], n)
		}
	}
}
