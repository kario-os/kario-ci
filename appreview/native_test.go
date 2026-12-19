package appreview

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"slices"
	"testing"
)

// A dynamic program's imports a reviewer looks at are listed with why; a
// file with no imports is said to be static; files that are not ELF are
// left out.
func TestNativeFiles(t *testing.T) {
	sh, err := os.ReadFile("/bin/sh")
	if err != nil || !bytes.HasPrefix(sh, []byte(elf.ELFMAG)) {
		t.Skip("no ELF /bin/sh")
	}
	files := map[string][]byte{"lib/x86_64/tool.so": sh, "bin/static": tinyELF(), "main.js": []byte("export {}")}
	got := NativeFiles(files)
	if len(got) != 2 || got[0].File != "bin/static" || got[1].File != "lib/x86_64/tool.so" {
		t.Fatalf("%+v", got)
	}
	if s := got[0]; !s.Static || s.All != 0 || len(s.Imports) != 0 || s.Error != "" || s.Arch != "x86_64" {
		t.Errorf("static: %+v", s)
	}
	d := got[1]
	var syms []string
	for _, im := range d.Imports {
		syms = append(syms, im.Symbol)
		if im.Why == "" {
			t.Errorf("%s without why", im.Symbol)
		}
	}
	// A shell starts programs: whichever C library it is built on, it
	// imports one of these.
	if d.Static || d.All == 0 || len(d.Libraries) == 0 || !slices.ContainsFunc(syms, func(s string) bool {
		return s == "fork" || s == "vfork" || s == "execve" || s == "posix_spawn" || s == "clone"
	}) {
		t.Errorf("/bin/sh: %+v", d)
	}
	if !slices.IsSorted(syms) {
		t.Errorf("imports not sorted: %v", syms)
	}
	if bad := NativeFiles(map[string][]byte{"x.so": append([]byte(elf.ELFMAG), 9, 9, 9)}); len(bad) != 1 || bad[0].Error == "" {
		t.Errorf("a broken ELF: %+v", bad)
	}
}

// tinyELF is an x86-64 executable's header and nothing else.
func tinyELF() []byte {
	h := make([]byte, 64)
	copy(h, elf.ELFMAG)
	h[elf.EI_CLASS], h[elf.EI_DATA], h[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)
	binary.LittleEndian.PutUint16(h[16:], uint16(elf.ET_EXEC))
	binary.LittleEndian.PutUint16(h[18:], uint16(elf.EM_X86_64))
	binary.LittleEndian.PutUint32(h[20:], uint32(elf.EV_CURRENT))
	binary.LittleEndian.PutUint16(h[52:], 64)
	return h
}
