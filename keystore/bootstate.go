package keystore

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// The boot state comes from the words the bootloader adds to the kernel
// command line, as ABL does and the emulator's U-Boot (kario_boot) does
// after it (43-phone-partitions.md §7.1, §8.8.4). Read in the system, it
// is only as good as the system reading it: a product's keystore takes it
// from the TEE, to which the bootloader hands it.

// Attestation.Boot of a device whose bootloader said how it booted:
// BootGreen locked and verified with Kario's key, BootYellow locked and
// verified with the owner's key (avb_custom_key), BootRed not verified
// (also a colour no bootloader writes). An unlocked one (orange) attests
// BootUnlocked, as one unlocked in Settings does; without the words the
// boot state is BootState (simulated: the emulator's runqemu path, a
// developer machine). The vbmeta digest, when given, follows the colour
// (BootVBMeta).
const (
	BootGreen  = "verified-boot:green"
	BootYellow = "verified-boot:yellow"
	BootRed    = "verified-boot:red"
	// BootVBMeta joins the vbmeta digest to the state:
	// "verified-boot:green;vbmeta=<hex>".
	BootVBMeta = ";vbmeta="
)

// The words, and the colours as boot/policy's kbp_color_word writes them.
const (
	wordBootState = "androidboot.verifiedbootstate"
	wordVBMeta    = "androidboot.vbmeta.digest"
	colourGreen   = "green"
	colourYellow  = "yellow"
	colourOrange  = "orange"
	colourRed     = "red"
)

// colourRank orders the colours from the best: when the word is given more
// than once the worst one counts, orange the worst of all (the device is
// unlocked whatever else is said).
var colourRank = map[string]int{colourGreen: 0, colourYellow: 1, colourRed: 2, colourOrange: 3}

// Bootloader is what the bootloader said of this boot.
type Bootloader struct {
	// Colour is androidboot.verifiedbootstate's: green, yellow, orange or
	// red (a word that is none of them reads as red); "" without it.
	Colour string
	// VBMeta is androidboot.vbmeta.digest's, lower-case hex (SHA-256 or
	// SHA-512), or "".
	VBMeta string
	// Odd says what was not as a bootloader writes it, for the log.
	Odd []string
}

// ParseCmdline reads the bootloader's words from a kernel command line.
func ParseCmdline(cmdline string) Bootloader {
	var b Bootloader
	var colours, digests []string
	for _, w := range strings.Fields(cmdline) {
		k, v, _ := strings.Cut(w, "=")
		switch k {
		case wordBootState:
			if _, ok := colourRank[v]; !ok {
				b.Odd = append(b.Odd, fmt.Sprintf("%s=%q is no colour: read as red", k, v))
				v = colourRed
			}
			colours = append(colours, v)
		case wordVBMeta:
			digests = append(digests, v)
		}
	}
	if len(colours) == 0 {
		if len(digests) > 0 {
			b.Odd = append(b.Odd, wordVBMeta+" without "+wordBootState+": ignored")
		}
		return b
	}
	b.Colour = slices.MaxFunc(colours, func(x, y string) int { return colourRank[x] - colourRank[y] })
	if slices.ContainsFunc(colours, func(c string) bool { return c != b.Colour }) {
		b.Odd = append(b.Odd, fmt.Sprintf("%s given %d times (%s): %s counts", wordBootState, len(colours), strings.Join(colours, ", "), b.Colour))
	}
	switch d := slices.Compact(slices.Clone(digests)); {
	case len(d) > 1:
		b.Odd = append(b.Odd, fmt.Sprintf("%s given %d times, different: none counts", wordVBMeta, len(digests)))
	case len(d) == 1 && !isDigest(d[0]):
		b.Odd = append(b.Odd, fmt.Sprintf("%s=%q is no SHA-256 or SHA-512 digest: ignored", wordVBMeta, d[0]))
	case len(d) == 1:
		b.VBMeta = strings.ToLower(d[0])
	}
	return b
}

func isDigest(s string) bool {
	if len(s) != 64 && len(s) != 128 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F')
	})
}

// ReadCmdline is ParseCmdline of the file at path (/proc/cmdline). An empty
// path is no command line: the boot state stays simulated. A file that
// cannot be read reads as red: a boot state nobody can tell is not
// verified.
func ReadCmdline(path string) Bootloader {
	if path == "" {
		return Bootloader{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Bootloader{Colour: colourRed, Odd: []string{fmt.Sprintf("%v: read as red", err)}}
	}
	return ParseCmdline(string(raw))
}

// State is what an attestation says of the boot (Attestation.Boot).
func (b Bootloader) State() string {
	var st string
	switch b.Colour {
	case "":
		return BootState
	case colourOrange:
		return BootUnlocked
	case colourGreen:
		st = BootGreen
	case colourYellow:
		st = BootYellow
	default:
		st = BootRed
	}
	if b.VBMeta != "" {
		st += BootVBMeta + b.VBMeta
	}
	return st
}

// ParseBoot splits an attestation's boot state into the state (BootGreen,
// BootUnlocked, ...) and the vbmeta digest ("" if none).
func ParseBoot(boot string) (state, vbmeta string) {
	state, vbmeta, _ = strings.Cut(boot, BootVBMeta)
	return state, vbmeta
}

// SetBoot records what the bootloader said of this boot (keystored, as it
// starts). Orange unlocks the device as Settings' unlock does (every app
// key erased, the unlock flag and the ever-unlocked record written), the
// first time it is seen: unlocked says whether it did so now. The keys
// being the credential class's and that class locked, the ever-unlocked
// record is written now, the erase and then the flag when it opens (the
// first right lock-screen PIN): a restart before that finds the flag
// missing and the erase still owed. The device then stays unlocked until
// the bootloader is locked again, which wipes the data and the flag with
// it.
func (s *Store) SetBoot(b Bootloader) (unlocked bool, err error) {
	s.mu.Lock()
	s.boot = b
	s.mu.Unlock()
	if b.Colour != colourOrange {
		return false, nil
	}
	if !s.Unlocked() {
		s.mu.Lock()
		wait := s.ce.locked.Load()
		if wait {
			s.ce.unlock = "by the bootloader"
		}
		s.mu.Unlock()
		if wait {
			return true, s.recordEverUnlocked("by the bootloader")
		}
		return true, s.setUnlocked(true, "by the bootloader")
	}
	if _, err := os.Stat(EverUnlockedPath(s.dir)); err == nil {
		return false, nil
	}
	return false, s.recordEverUnlocked("by the bootloader")
}

// bootUnlocked: the bootloader said this boot is unlocked.
func (s *Store) bootUnlocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.boot.Colour == colourOrange
}
