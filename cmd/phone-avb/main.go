// phone-avb checks a slot's vbmeta image (Android Verified Boot 2.0,
// package ota/avb) for phone-initramfs, before it maps the slot through
// dm-verity (slot-avb, 43-phone-partitions.md §7.1):
//
//	phone-avb check [-raise] -key avb.pub.pem -rollback FILE -partition rootfs -verity DESC [-image boot=FILE]... VBMETA
//
// The vbmeta must be signed with the key (Kario's AVB key), its rollback
// index not below the minimum FILE stores (rollback_index=<n>; no file: 0),
// and its one hashtree descriptor for the partition the slot's verity
// descriptor DESC, whose CMS signature the caller has checked: the two are
// signed apart and must describe the same tree. Each -image is checked
// against the vbmeta's hash descriptor of that name. Without a VBMETA file
// (a slot written before Kario made vbmeta images) the check passes only
// while no minimum above 0 is stored. -raise (the slot is the good one,
// marked so after it came up healthy): the stored minimum rises to the
// slot's rollback index.
//
//	phone-avb chain -key avb.pub.pem [-chain vbmeta_system=FILE -chain-key avb-system.pub.pem] \
//	    -partition system -verity DESC -digest HEX VBMETA
//
// On a board whose bootloader verifies the slot (43-phone-partitions.md
// §8.8.1), VBMETA and FILE are the slot's vbmeta and vbmeta_system
// partitions: VBMETA signed with Kario's AVB key, its one chain descriptor
// for that partition naming the -chain-key (Kario's system AVB key) at
// rollback index location 1, FILE signed with it and chaining no further;
// the one hashtree descriptor for the partition (in FILE; in VBMETA without
// -chain) the slot's verity descriptor DESC; and the vbmeta digest of the
// two the HEX the bootloader passed as androidboot.vbmeta.digest: the
// images it verified. No rollback minimum is kept: the bootloader's
// counts.
//
// Exit status 1, the reason on stderr: the slot is refused.
package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kario-os/kario/ota/avb"
	"github.com/kario-os/kario/ota/verity"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var msg string
	var err error
	switch os.Args[1] {
	case "check":
		msg, err = check(os.Args[2:])
	case "chain":
		msg, err = chain(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "phone-avb:", err)
		os.Exit(1)
	}
	fmt.Println(msg)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: phone-avb check [-raise] -key KEY -rollback FILE -partition NAME -verity DESC [-image NAME=FILE]... VBMETA\n"+
		"       phone-avb chain -key KEY [-chain NAME=FILE -chain-key KEY] -partition NAME -verity DESC -digest HEX VBMETA")
	os.Exit(2)
}

// readVBMeta parses the vbmeta image at the start of path (a file or a
// partition) and checks its signature with the key in keyPath.
func readVBMeta(path, keyPath string) (*avb.VBMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, avb.MaxSize))
	f.Close()
	if err != nil {
		return nil, err
	}
	key, err := readKey(keyPath)
	if err != nil {
		return nil, err
	}
	v, err := avb.Parse(b)
	if err != nil {
		return nil, err
	}
	return v, v.Verify(key)
}

func readKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return avb.ReadPublicKey(b)
}

// slotDescriptor checks that t is the slot's verity descriptor in path.
func slotDescriptor(t avb.HashtreeDescriptor, path string) error {
	got, err := t.Verity()
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	want, err := verity.ParseDescriptor(b)
	if err != nil {
		return err
	}
	if !got.Equal(want) {
		return fmt.Errorf("the hashtree descriptor of %s is not the slot's verity descriptor", t.Partition)
	}
	return nil
}

func chain(args []string) (string, error) {
	fl := flag.NewFlagSet("chain", flag.ExitOnError)
	keyPath := fl.String("key", "", "Kario's AVB public key, vbmeta's (PEM, or AVB's encoding)")
	chained := fl.String("chain", "", "NAME=FILE: the partition vbmeta chains to and its vbmeta image")
	chainKeyPath := fl.String("chain-key", "", "Kario's system AVB public key, the chained image's")
	partition := fl.String("partition", "", "the root partition's name, without its slot suffix")
	descPath := fl.String("verity", "", "the slot's verity descriptor, its signature checked")
	digest := fl.String("digest", "", "androidboot.vbmeta.digest from the kernel command line")
	_ = fl.Parse(args)
	name, file, _ := strings.Cut(*chained, "=")
	if *keyPath == "" || *partition == "" || *descPath == "" || fl.NArg() != 1 ||
		(*chained != "" && (name == "" || file == "" || *chainKeyPath == "")) {
		usage()
	}
	want, err := hex.DecodeString(*digest)
	if *digest == "" || err != nil || len(want) != 32 {
		return "", fmt.Errorf("the bootloader gave no vbmeta digest (androidboot.vbmeta.digest=%q): it vouched for no vbmeta", *digest)
	}
	v, err := readVBMeta(fl.Arg(0), *keyPath)
	if err != nil {
		return "", err
	}
	images := []*avb.VBMeta{v}
	root, rootName := v, "vbmeta"
	msg := fmt.Sprintf("vbmeta signed with Kario's AVB key, rollback index %d", v.RollbackIndex)
	if *chained != "" {
		c, err := v.Chain(name)
		if err != nil {
			return "", err
		}
		key, err := readKey(*chainKeyPath)
		if err != nil {
			return "", err
		}
		switch {
		case !bytes.Equal(c.PublicKey, key):
			return "", fmt.Errorf("vbmeta: its chain descriptor of %s names another key than Kario's system AVB key", name)
		case c.RollbackIndexLocation != 1:
			return "", fmt.Errorf("vbmeta: its chain descriptor of %s has rollback index location %d, not 1", name, c.RollbackIndexLocation)
		case c.Flags&avb.ChainNoAB != 0:
			return "", fmt.Errorf("vbmeta: its chain descriptor of %s names a partition without a slot suffix", name)
		}
		s, err := readVBMeta(file, *chainKeyPath)
		if err != nil {
			return "", fmt.Errorf("%s: %v", name, strings.TrimPrefix(err.Error(), "vbmeta: "))
		}
		if len(s.Chains) > 0 {
			return "", fmt.Errorf("%s: chains on to %s (only vbmeta may chain)", name, s.Chains[0].Partition)
		}
		if len(v.Hashtrees) > 0 {
			return "", fmt.Errorf("vbmeta: a hashtree descriptor of %s beside its chain to %s", v.Hashtrees[0].Partition, name)
		}
		images = append(images, s)
		root, rootName = s, name
		msg += fmt.Sprintf(", %s with Kario's system AVB key, rollback index %d", name, s.RollbackIndex)
	}
	t, err := root.Hashtree(*partition)
	if err != nil {
		return "", fmt.Errorf("%s: %v", rootName, strings.TrimPrefix(err.Error(), "vbmeta: "))
	}
	if err := slotDescriptor(t, *descPath); err != nil {
		return "", fmt.Errorf("%s: %w", rootName, err)
	}
	if got := avb.Digest(images...); !bytes.Equal(got[:], want) {
		return "", fmt.Errorf("the vbmeta digest %x is not the one the bootloader verified (%s)", got, *digest)
	}
	return msg + fmt.Sprintf(", %s as its verity descriptor, the vbmeta digest the bootloader verified", *partition), nil
}

type images map[string]string

func (m images) String() string { return fmt.Sprint(map[string]string(m)) }

func (m images) Set(s string) error {
	name, file, ok := strings.Cut(s, "=")
	if !ok || name == "" || file == "" {
		return errors.New("NAME=FILE")
	}
	m[name] = file
	return nil
}

func check(args []string) (string, error) {
	fl := flag.NewFlagSet("check", flag.ExitOnError)
	keyPath := fl.String("key", "", "Kario's AVB public key (PEM, or AVB's encoding)")
	rollbackPath := fl.String("rollback", "", "the stored minimum rollback index")
	partition := fl.String("partition", "", "the root partition's name, without its slot suffix")
	descPath := fl.String("verity", "", "the slot's verity descriptor, its signature checked")
	raise := fl.Bool("raise", false, "the slot is the good one: raise the stored minimum to its rollback index")
	imgs := images{}
	fl.Var(imgs, "image", "NAME=FILE: a partition checked against its hash descriptor (repeatable)")
	_ = fl.Parse(args)
	if *keyPath == "" || *rollbackPath == "" || *partition == "" || *descPath == "" || fl.NArg() != 1 {
		usage()
	}
	stored, err := avb.ReadRollback(*rollbackPath)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(fl.Arg(0)); errors.Is(err, os.ErrNotExist) {
		if stored > 0 {
			return "", fmt.Errorf("no vbmeta image, and the stored minimum rollback index is %d", stored)
		}
		return "no vbmeta image (the slot was written before vbmeta images): the verity descriptor alone", nil
	}
	v, err := readVBMeta(fl.Arg(0), *keyPath)
	if err != nil {
		return "", err
	}
	if v.RollbackIndex < stored {
		return "", fmt.Errorf("vbmeta: rollback index %d, below the stored minimum %d", v.RollbackIndex, stored)
	}
	t, err := v.Hashtree(*partition)
	if err != nil {
		return "", err
	}
	if err := slotDescriptor(t, *descPath); err != nil {
		return "", fmt.Errorf("vbmeta: %w", err)
	}
	for name, file := range imgs {
		h, ok := v.Hash(name)
		if !ok {
			return "", fmt.Errorf("vbmeta: no hash descriptor for %s", name)
		}
		img, err := os.Open(file)
		if err != nil {
			return "", err
		}
		err = h.Check(img)
		img.Close()
		if err != nil {
			return "", err
		}
	}
	msg := fmt.Sprintf("vbmeta signed with Kario's AVB key, rollback index %d (stored minimum %d), %s as its verity descriptor", v.RollbackIndex, stored, *partition)
	if len(imgs) > 0 {
		msg += fmt.Sprintf(", %d hash descriptors match", len(imgs))
	}
	// The good slot starts whether or not the minimum can be raised: it is
	// the slot the phone falls back to.
	if *raise && v.RollbackIndex > stored {
		if err := avb.WriteRollback(*rollbackPath, v.RollbackIndex); err != nil {
			msg += fmt.Sprintf("; the stored minimum stays %d: %v", stored, err)
		} else {
			msg += fmt.Sprintf("; the stored minimum is now %d", v.RollbackIndex)
		}
	}
	return msg, nil
}
