package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/ota/avb"
	"github.com/kario-os/kario/ota/verity"
)

const avbtool = "../../yocto/meta-phone/recipes-devtools/avbtool/files/avbtool.py"

type fixture struct {
	t    *testing.T
	dir  string
	desc verity.Descriptor
}

func (f *fixture) at(n string) string { return filepath.Join(f.dir, n) }

func (f *fixture) run(name string, args ...string) {
	f.t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		f.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// setup: Kario's AVB key and another, a root slot's data and verity
// descriptor, a boot image, and the slot's hashtree descriptor and the
// boot image's hash footer made by avbtool, as phone-avb.bbclass makes
// them.
func setup(t *testing.T) *fixture {
	for _, tool := range []string{"python3", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	f := &fixture{t: t, dir: t.TempDir()}
	for _, k := range []string{"avb", "other"} {
		f.run("openssl", "genrsa", "-out", f.at(k+".key.pem"), "2048")
		f.run("openssl", "rsa", "-in", f.at(k+".key.pem"), "-pubout", "-out", f.at(k+".pub.pem"))
	}
	data := make([]byte, 200*verity.BlockSize)
	_, _ = rand.Read(data)
	salt := make([]byte, 32)
	_, _ = rand.Read(salt)
	h := verity.NewHasher(salt, 200)
	_, _ = h.Write(data)
	_, root, _ := h.Tree()
	f.desc = verity.Descriptor{DataBlocks: 200, HashOffset: uint64(len(data)), Salt: salt, RootHash: root}
	_ = os.WriteFile(f.at("rootfs_a.verity"), f.desc.Marshal(), 0o644)
	_ = os.WriteFile(f.at("rootfs.data"), data, 0o644)
	f.run("python3", avbtool, "add_hashtree_footer", "--image", f.at("rootfs.data"), "--partition_name", "rootfs",
		"--hash_algorithm", "sha256", "--salt", hex.EncodeToString(salt), "--do_not_generate_fec",
		"--do_not_append_vbmeta_image", "--output_vbmeta_image", f.at("rootfs.vbmeta"))
	boot := make([]byte, 50000)
	_, _ = rand.Read(boot)
	_ = os.WriteFile(f.at("boot.img"), boot, 0o644)
	_ = os.WriteFile(f.at("boot.footer"), boot, 0o644)
	f.run("python3", avbtool, "add_hash_footer", "--image", f.at("boot.footer"), "--partition_name", "boot",
		"--hash_algorithm", "sha256", "--dynamic_partition_size")
	return f
}

// vbmeta makes the slot's vbmeta image with the rollback index, signed
// with the key.
func (f *fixture) vbmeta(name, key string, rollback int) string {
	f.run("python3", avbtool, "make_vbmeta_image", "--output", f.at(name), "--key", f.at(key+".key.pem"),
		"--algorithm", "SHA256_RSA2048", "--rollback_index", fmt.Sprint(rollback),
		"--include_descriptors_from_image", f.at("boot.footer"), "--include_descriptors_from_image", f.at("rootfs.vbmeta"))
	return f.at(name)
}

func (f *fixture) check(vbmeta string, extra ...string) (string, error) {
	args := append([]string{"-key", f.at("avb.pub.pem"), "-rollback", f.at("rollback_index"), "-partition", "rootfs",
		"-verity", f.at("rootfs_a.verity")}, extra...)
	return check(append(args, vbmeta))
}

func (f *fixture) stored() uint64 {
	n, err := avb.ReadRollback(f.at("rollback_index"))
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestCheck(t *testing.T) {
	f := setup(t)
	v5 := f.vbmeta("vbmeta5.img", "avb", 5)
	msg, err := f.check(v5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "rollback index 5 (stored minimum 0)") || f.stored() != 0 {
		t.Errorf("%s; stored %d", msg, f.stored())
	}
	// The good slot raises the minimum; an older image is refused from then on.
	if msg, err := f.check(v5, "-raise"); err != nil || !strings.Contains(msg, "the stored minimum is now 5") || f.stored() != 5 {
		t.Errorf("raised: %q, %v, stored %d", msg, err, f.stored())
	}
	v4 := f.vbmeta("vbmeta4.img", "avb", 4)
	if _, err := f.check(v4); err == nil || !strings.Contains(err.Error(), "rollback index 4, below the stored minimum 5") {
		t.Errorf("rolled back: %v", err)
	}
	if _, err := f.check(v5, "-raise"); err != nil || f.stored() != 5 {
		t.Errorf("the same index again: %v, stored %d", err, f.stored())
	}
	if _, err := f.check(f.vbmeta("vbmeta6.img", "avb", 6)); err != nil || f.stored() != 5 {
		t.Errorf("a newer slot not yet good: %v, stored %d", err, f.stored())
	}
	// No vbmeta: only while no minimum is kept.
	if _, err := f.check(f.at("none.img")); err == nil || !strings.Contains(err.Error(), "no vbmeta image, and the stored minimum rollback index is 5") {
		t.Errorf("no vbmeta, a minimum stored: %v", err)
	}
	_ = os.Remove(f.at("rollback_index"))
	if msg, err := f.check(f.at("none.img")); err != nil || !strings.Contains(msg, "the verity descriptor alone") {
		t.Errorf("no vbmeta, none stored: %q, %v", msg, err)
	}
	_ = os.WriteFile(f.at("rollback_index"), []byte("rollback_index=x\n"), 0o644)
	if _, err := f.check(v5); err == nil {
		t.Error("an unreadable minimum: the slot passed")
	}
	_ = os.Remove(f.at("rollback_index"))
	if _, err := f.check(f.vbmeta("other.img", "other", 5)); err == nil || !strings.Contains(err.Error(), "another key") {
		t.Errorf("signed with another key: %v", err)
	}
	// A verity descriptor that is not the vbmeta's (a slot's descriptor and
	// vbmeta from different builds).
	d := f.desc
	d.RootHash = sha256.Sum256([]byte("another build"))
	_ = os.WriteFile(f.at("rootfs_a.verity"), d.Marshal(), 0o644)
	if _, err := f.check(v5); err == nil || !strings.Contains(err.Error(), "not the slot's verity descriptor") {
		t.Errorf("another root hash: %v", err)
	}
	_ = os.WriteFile(f.at("rootfs_a.verity"), f.desc.Marshal(), 0o644)
	if _, err := check([]string{"-key", f.at("avb.pub.pem"), "-rollback", f.at("rollback_index"), "-partition", "system",
		"-verity", f.at("rootfs_a.verity"), v5}); err == nil {
		t.Error("no hashtree descriptor for the board's root partition: passed")
	}
}

func TestCheckBootImage(t *testing.T) {
	f := setup(t)
	v := f.vbmeta("vbmeta.img", "avb", 1)
	if msg, err := f.check(v, "-image", "boot="+f.at("boot.img")); err != nil || !strings.Contains(msg, "1 hash descriptors match") {
		t.Fatalf("%q, %v", msg, err)
	}
	b, _ := os.ReadFile(f.at("boot.img"))
	b[100] ^= 1
	_ = os.WriteFile(f.at("boot.img"), b, 0o644)
	if _, err := f.check(v, "-image", "boot="+f.at("boot.img")); err == nil || !strings.Contains(err.Error(), "boot: its hash does not match") {
		t.Errorf("a changed boot image: %v", err)
	}
	if _, err := f.check(v, "-image", "dtbo="+f.at("boot.img")); err == nil || !strings.Contains(err.Error(), "no hash descriptor for dtbo") {
		t.Errorf("a partition the vbmeta has no descriptor for: %v", err)
	}
}

// chained makes the chained pair as phone-avb.py does on a board whose
// bootloader verifies vbmeta_system: vbmeta_system (the root's hashtree
// descriptor) signed with sysKey, vbmeta (boot's hash descriptor, a chain
// descriptor naming chainKey) signed with key; and their digest.
func (f *fixture) chained(name, key, sysKey, chainKey string, rollback int) (string, string, string) {
	f.run("python3", avbtool, "extract_public_key", "--key", f.at(chainKey+".key.pem"), "--output", f.at(chainKey+".avbpubkey"))
	dir := f.at(name)
	_ = os.MkdirAll(dir, 0o755)
	vb, sys := filepath.Join(dir, "vbmeta.img"), filepath.Join(dir, "vbmeta_system.img")
	f.run("python3", avbtool, "make_vbmeta_image", "--output", sys, "--key", f.at(sysKey+".key.pem"),
		"--algorithm", "SHA256_RSA2048", "--rollback_index", fmt.Sprint(rollback), "--padding_size", "4096",
		"--include_descriptors_from_image", f.at("rootfs.vbmeta"))
	f.run("python3", avbtool, "make_vbmeta_image", "--output", vb, "--key", f.at(key+".key.pem"),
		"--algorithm", "SHA256_RSA2048", "--rollback_index", fmt.Sprint(rollback), "--padding_size", "4096",
		"--include_descriptors_from_image", f.at("boot.footer"), "--chain_partition", "vbmeta_system:1:"+f.at(chainKey+".avbpubkey"))
	out, err := exec.Command("python3", avbtool, "calculate_vbmeta_digest", "--image", vb, "--hash_algorithm", "sha256").Output()
	if err != nil {
		f.t.Fatal(err)
	}
	return vb, sys, strings.TrimSpace(string(out))
}

func (f *fixture) chain(vbmeta, sys, digest string) (string, error) {
	args := []string{"-key", f.at("avb.pub.pem"), "-partition", "rootfs", "-verity", f.at("rootfs_a.verity"), "-digest", digest}
	if sys != "" {
		args = append(args, "-chain", "vbmeta_system="+sys, "-chain-key", f.at("system.pub.pem"))
	}
	return chain(append(args, vbmeta))
}

func TestChain(t *testing.T) {
	f := setup(t)
	f.run("openssl", "genrsa", "-out", f.at("system.key.pem"), "2048")
	f.run("openssl", "rsa", "-in", f.at("system.key.pem"), "-pubout", "-out", f.at("system.pub.pem"))
	vb, sys, digest := f.chained("good", "avb", "system", "system", 7002)
	msg, err := f.chain(vb, sys, digest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "rollback index 7002, vbmeta_system with Kario's system AVB key, rollback index 7002") ||
		!strings.Contains(msg, "the vbmeta digest the bootloader verified") {
		t.Errorf("%q", msg)
	}
	if _, err := f.chain(vb, sys, strings.ToUpper(digest)); err != nil {
		t.Errorf("the digest in capitals: %v", err)
	}
	// No rollback minimum here: an older pair the bootloader verified passes.
	old, oldSys, oldDigest := f.chained("old", "avb", "system", "system", 7001)
	if _, err := f.chain(old, oldSys, oldDigest); err != nil {
		t.Errorf("an older pair the bootloader vouched for: %v", err)
	}
	// A byte of its descriptors, which the signature covers; a byte of the
	// authentication block's padding after the signature, which only the
	// digest does.
	tampered, padded := f.at("tampered.img"), f.at("padded.img")
	b, _ := os.ReadFile(sys)
	auth := int(binary.BigEndian.Uint64(b[12:]))
	b[avb.HeaderSize+auth+100] ^= 1
	_ = os.WriteFile(tampered, b, 0o644)
	b[avb.HeaderSize+auth+100] ^= 1
	b[avb.HeaderSize+auth-1] ^= 1
	_ = os.WriteFile(padded, b, 0o644)
	for _, c := range []struct {
		name, vbmeta, sys, digest, want string
	}{
		{"no digest on the command line", vb, sys, "", "the bootloader gave no vbmeta digest"},
		{"a digest cut short", vb, sys, digest[:62], "the bootloader gave no vbmeta digest"},
		{"another pair than the bootloader verified", old, oldSys, digest, "is not the one the bootloader verified"},
		{"vbmeta_system of another pair", vb, oldSys, digest, "is not the one the bootloader verified"},
		{"a changed vbmeta_system", vb, tampered, digest, "vbmeta_system: its hash does not match"},
		{"vbmeta_system changed where nothing is signed", vb, padded, digest, "is not the one the bootloader verified"},
		{"no vbmeta_system read", vb, "", digest, "0 hashtree descriptors for rootfs"},
		{"no vbmeta_system partition", vb, f.at("none.img"), digest, "no such file"},
	} {
		if _, err := f.chain(c.vbmeta, c.sys, c.digest); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// Each key in its place: vbmeta signed with Kario's AVB key, its chain
	// descriptor naming the system key, vbmeta_system signed with that.
	for _, c := range []struct {
		name, key, sysKey, chainKey, want string
	}{
		{"vbmeta signed with another key", "other", "system", "system", "vbmeta: signed with another key"},
		{"vbmeta_system signed with another key", "avb", "other", "system", "vbmeta_system: signed with another key"},
		{"the chain to another key", "avb", "other", "other", "names another key than Kario's system AVB key"},
		{"vbmeta_system signed with Kario's AVB key", "avb", "avb", "avb", "names another key"},
	} {
		vb, sys, digest := f.chained(strings.ReplaceAll(c.name, " ", "-"), c.key, c.sysKey, c.chainKey, 7002)
		if _, err := f.chain(vb, sys, digest); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// vbmeta_system vouching for another root than the slot's descriptor.
	d := f.desc
	d.RootHash = sha256.Sum256([]byte("another build"))
	_ = os.WriteFile(f.at("rootfs_a.verity"), d.Marshal(), 0o644)
	if _, err := f.chain(vb, sys, digest); err == nil || !strings.Contains(err.Error(), "vbmeta_system: the hashtree descriptor of rootfs is not the slot's verity descriptor") {
		t.Errorf("another root: %v", err)
	}
	_ = os.WriteFile(f.at("rootfs_a.verity"), f.desc.Marshal(), 0o644)
	// A board whose bootloader verifies a vbmeta without vbmeta_system: the
	// root's hashtree descriptor in vbmeta itself.
	single := f.vbmeta("single.img", "avb", 3)
	out, _ := exec.Command("python3", avbtool, "calculate_vbmeta_digest", "--image", single, "--hash_algorithm", "sha256").Output()
	if msg, err := f.chain(single, "", strings.TrimSpace(string(out))); err != nil || !strings.Contains(msg, "rollback index 3, rootfs as its verity descriptor") {
		t.Errorf("one vbmeta: %q, %v", msg, err)
	}
	if _, err := f.chain(single, sys, strings.TrimSpace(string(out))); err == nil || !strings.Contains(err.Error(), "0 chain descriptors for vbmeta_system") {
		t.Errorf("a vbmeta_system where vbmeta chains to none: %v", err)
	}
}

// A minimum that cannot be raised leaves the good slot starting.
func TestRaiseFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	f := setup(t)
	v := f.vbmeta("vbmeta.img", "avb", 3)
	ro := filepath.Join(f.dir, "ro")
	_ = os.Mkdir(ro, 0o555)
	msg, err := check([]string{"-raise", "-key", f.at("avb.pub.pem"), "-rollback", filepath.Join(ro, "rollback_index"),
		"-partition", "rootfs", "-verity", f.at("rootfs_a.verity"), v})
	if err != nil || !strings.Contains(msg, "the stored minimum stays 0") {
		t.Errorf("%q, %v", msg, err)
	}
}
