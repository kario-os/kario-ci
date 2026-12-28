package pkg

import (
	"archive/tar"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fatPackage is setup's app with libraries for both architectures.
func fatPackage(t *testing.T, version string) (dir string, dev Developer, roots Roots, raw []byte) {
	t.Helper()
	dir, dev, roots = setup(t)
	for _, a := range Arches {
		must(t, os.MkdirAll(filepath.Join(dir, LibDir, a), 0o755))
		must(t, os.WriteFile(filepath.Join(dir, LibDir, a, "codec.so"), []byte("ELF for "+a+" "+version), 0o644))
	}
	raw, err := Build(dir, dev)
	must(t, err)
	return dir, dev, roots, raw
}

func paths(files []File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestLibArch(t *testing.T) {
	for p, want := range map[string]string{
		"lib/arm64/codec.so": ArchARM64, "lib/x86_64/a/b.so": ArchX86_64,
		"lib/riscv64/codec.so": "", "lib/arm64": "", "lib/arm64/": "", "res/lib/arm64/x.so": "", "main.js": "",
	} {
		if got := LibArch(p); got != want {
			t.Errorf("LibArch(%q) = %q, want %q", p, got, want)
		}
	}
	if !Thinnable("lib/x86_64/codec.so", ArchARM64) || Thinnable("lib/arm64/codec.so", ArchARM64) || Thinnable("lib/x86_64/codec.so", "") ||
		Thinnable("lib/x86_64/codec.so", "riscv64") || Thinnable("main.js", ArchARM64) {
		t.Fatal("Thinnable")
	}
}

// A package thinned for a device verifies against the developer's
// signature on that device and keeps only that architecture's libraries;
// it is the same bytes each time, with the digest ThinnedFor gives. A
// missing library of the device's own architecture, or any other missing
// or changed file, still fails, and so does a thinned package where all
// of it is required (Open).
func TestThin(t *testing.T) {
	t.Run("verifies", func(t *testing.T) {
		_, _, roots, raw := fatPackage(t, "1.0")
		thin, err := Thin(raw, ArchARM64)
		must(t, err)
		again, _ := Thin(raw, ArchARM64)
		if len(thin) >= len(raw) || !bytes.Equal(thin, again) {
			t.Fatalf("thinned %d of %d bytes; deterministic %v", len(thin), len(raw), bytes.Equal(thin, again))
		}
		p, err := OpenFor(thin, roots, ArchARM64)
		must(t, err)
		if got := paths(p.Files); !slices.Contains(got, "lib/arm64/codec.so") || slices.Contains(got, "lib/x86_64/codec.so") {
			t.Fatalf("files %v", got)
		}
		if _, err := Open(thin, roots); err == nil || !strings.Contains(err.Error(), "lib/x86_64/codec.so: differs from the signed list") {
			t.Fatalf("Open of a thinned package: %v", err)
		}
		// The whole package on a device: the other architecture is checked
		// and left out.
		p, err = OpenFor(raw, roots, ArchARM64)
		must(t, err)
		if slices.Contains(paths(p.Files), "lib/x86_64/codec.so") || p.Data["lib/x86_64/codec.so"] != nil {
			t.Fatalf("files %v", paths(p.Files))
		}
		th, err := ThinnedFor(raw)
		must(t, err)
		sum := sha256.Sum256(thin)
		if th[ArchARM64] != (Thinned{len(thin), hex.EncodeToString(sum[:])}) || th[ArchX86_64].Size == 0 {
			t.Fatalf("ThinnedFor %+v", th)
		}
		installed := filepath.Join(t.TempDir(), "app")
		must(t, p.Extract(installed))
		must(t, VerifyDirFor(installed, ArchARM64, roots))
		if err := VerifyDir(installed, roots); err == nil {
			t.Fatal("VerifyDir took a thinned installation as whole")
		}
		must(t, os.Remove(filepath.Join(installed, "lib", "arm64", "codec.so")))
		if err := VerifyDirFor(installed, ArchARM64, roots); err == nil {
			t.Fatal("verified without the device's own library")
		}
	})
	t.Run("refuses", func(t *testing.T) {
		_, _, roots, raw := fatPackage(t, "1.0")
		drop := func(name string) []byte {
			return rewrite(t, raw, func(h *tar.Header, b []byte) []byte {
				if h.Name == name {
					return nil
				}
				return b
			})
		}
		for _, c := range []struct {
			name string
			raw  []byte
			arch string
		}{
			{"own architecture's library missing", drop("lib/arm64/codec.so"), ArchARM64},
			{"another file missing", drop("res/icon.png"), ArchARM64},
			{"the manifest missing", drop("manifest.json"), ArchARM64},
			{"another architecture's library changed", rewrite(t, raw, func(h *tar.Header, b []byte) []byte {
				if h.Name == "lib/x86_64/codec.so" {
					return []byte("ELF for x86_64 1.0!")
				}
				return b
			}), ArchARM64},
			{"no architecture: nothing may be missing", drop("lib/x86_64/codec.so"), ""},
			{"an unknown architecture: nothing may be missing", drop("lib/x86_64/codec.so"), "riscv64"},
		} {
			if _, err := OpenFor(c.raw, roots, c.arch); err == nil {
				t.Errorf("%s: verified", c.name)
			}
		}
		if p, err := OpenFor(drop("lib/x86_64/codec.so"), roots, ArchARM64); err != nil || len(p.Files) != 4 {
			t.Fatalf("thinned by hand: %v", err)
		}
	})
	t.Run("delta", func(t *testing.T) {
		dir, dev, roots, v1 := fatPackage(t, "1.0")
		must(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id": "com.example.notes", "version": "1.1", "exec": "notes"}`), 0o644))
		for _, a := range Arches {
			must(t, os.WriteFile(filepath.Join(dir, LibDir, a, "codec.so"), []byte("ELF for "+a+" 1.1"), 0o644))
		}
		v2, err := Build(dir, dev)
		must(t, err)
		p1, err := OpenFor(mustThin(t, v1, ArchARM64), roots, ArchARM64)
		must(t, err)
		installed := filepath.Join(t.TempDir(), "app")
		must(t, p1.Extract(installed))
		delta, err := MakeDelta(v1, v2)
		must(t, err)
		want := mustThin(t, v2, ArchARM64)
		// The store's thinned delta and a whole one give the same package.
		for name, d := range map[string][]byte{"thinned": mustThin(t, delta, ArchARM64), "whole": delta} {
			if !IsDelta(d) {
				t.Fatalf("%s: not a delta", name)
			}
			got, err := ApplyDeltaFor(d, installed, ArchARM64)
			must(t, err)
			if !bytes.Equal(got, want) {
				t.Fatalf("%s delta: not the thinned package", name)
			}
			if _, err := OpenFor(got, roots, ArchARM64); err != nil {
				t.Fatalf("%s delta: %v", name, err)
			}
		}
		if _, err := ApplyDelta(mustThin(t, delta, ArchARM64), installed); err == nil {
			t.Fatal("a whole package rebuilt from a thinned installation")
		}
	})
}

// A signed list that names a file twice cannot make room for a file it
// does not name.
func TestOpenSignedTwice(t *testing.T) {
	dir, dev, roots := setup(t)
	raw, err := Build(dir, dev)
	must(t, err)
	var sig Signature
	raw = rewrite(t, raw, func(h *tar.Header, b []byte) []byte {
		if h.Name != SigPath {
			return b
		}
		must(t, json.Unmarshal(b, &sig))
		sig.Files = append(sig.Files, sig.Files[0])
		sig.Sig = b64.EncodeToString(ed25519.Sign(dev.Key, sig.signedBytes()))
		out, _ := json.Marshal(sig)
		return out
	}, func(tw *tar.Writer) {
		must(t, tw.WriteHeader(&tar.Header{Name: "unlisted.sh", Mode: 0o755, Size: 1, Typeflag: tar.TypeReg}))
		_, _ = tw.Write([]byte("x"))
	})
	if _, err := Open(raw, roots); err == nil || !strings.Contains(err.Error(), "twice in the signed list") {
		t.Fatalf("got %v", err)
	}
}

// ThinTo and MakeDeltaTo write, a file at a time, the bytes Thin and
// MakeDelta make in memory: also from a tar whose files are not in the
// signed list's order, and for a name too long for a plain tar header.
// What they refuse, Thin and MakeDelta refuse.
func TestThinToMakeDeltaTo(t *testing.T) {
	dir, dev, _, _ := fatPackage(t, "1.0")
	long := filepath.Join(dir, "res", strings.Repeat("n", 120)+".png")
	must(t, os.WriteFile(long, []byte("a long name"), 0o644))
	v1, err := Build(dir, dev)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"id": "com.example.notes", "version": "1.1", "exec": "notes"}`), 0o644))
	for _, a := range Arches {
		must(t, os.WriteFile(filepath.Join(dir, LibDir, a, "codec.so"), []byte("ELF for "+a+" 1.1"), 0o644))
	}
	must(t, os.WriteFile(long, []byte("a long name, changed"), 0o644))
	v2, err := Build(dir, dev)
	must(t, err)
	thinTo := func(raw []byte, arch string) ([]byte, error) {
		var out bytes.Buffer
		err := ThinTo(&out, bytes.NewReader(raw), int64(len(raw)), arch)
		return out.Bytes(), err
	}
	deltaTo := func(old, nw []byte, arch string) ([]byte, error) {
		var out bytes.Buffer
		err := MakeDeltaTo(&out, bytes.NewReader(old), int64(len(old)), bytes.NewReader(nw), int64(len(nw)), arch)
		return out.Bytes(), err
	}
	for name, p := range map[string][2][]byte{"built": {v1, v2}, "reversed": {reversed(t, v1), reversed(t, v2)}} {
		for _, arch := range []string{"", ArchARM64, ArchX86_64, "riscv64"} {
			got, err := thinTo(p[1], arch)
			must(t, err)
			if want := mustThin(t, p[1], arch); !bytes.Equal(got, want) {
				t.Errorf("%s, %q: ThinTo wrote %d bytes, Thin made %d other ones", name, arch, len(got), len(want))
			}
			want, err := MakeDelta(p[0], p[1])
			must(t, err)
			if arch != "" {
				want = mustThin(t, want, arch)
			}
			got, err = deltaTo(p[0], p[1], arch)
			must(t, err)
			if !bytes.Equal(got, want) {
				t.Errorf("%s, %q: MakeDeltaTo wrote %d bytes, Thin(MakeDelta) made %d other ones", name, arch, len(got), len(want))
			}
		}
	}

	other := t.TempDir()
	must(t, os.WriteFile(filepath.Join(other, "manifest.json"), []byte(`{"id": "com.example.other", "version": "1.0", "exec": "notes"}`), 0o644))
	must(t, os.WriteFile(filepath.Join(other, "notes"), []byte("#!/bin/sh\n"), 0o755))
	otherRaw, err := Build(other, dev)
	must(t, err)
	twice := rewrite(t, v2, keep, func(tw *tar.Writer) {
		must(t, tw.WriteHeader(&tar.Header{Name: "notes", Mode: 0o755, Size: 1, Typeflag: tar.TypeReg}))
		_, _ = tw.Write([]byte("x"))
	})
	cut := v2[:512+100]
	for name, c := range map[string][2][]byte{"another app": {otherRaw, v2}, "a file twice": {v1, twice}, "cut short": {v1, cut}, "not a tar": {v1, []byte("not a package")}} {
		_, merr := MakeDelta(c[0], c[1])
		if _, err := deltaTo(c[0], c[1], ArchARM64); err == nil || merr == nil {
			t.Errorf("%s: MakeDeltaTo %v, MakeDelta %v", name, err, merr)
		}
	}
	for name, raw := range map[string][]byte{"cut short": cut, "not a tar": []byte("not a package")} {
		_, terr := Thin(raw, ArchARM64)
		if _, err := thinTo(raw, ArchARM64); err == nil || terr == nil {
			t.Errorf("%s: ThinTo %v, Thin %v", name, err, terr)
		}
	}
	if err := ThinTo(io.Discard, bytes.NewReader(v2), MaxSize+1, ArchARM64); err == nil {
		t.Error("ThinTo took a package over the size limit")
	}
}

// reversed is the package with its tar entries in the opposite order.
func reversed(t *testing.T, raw []byte) []byte {
	t.Helper()
	type entry struct {
		h    *tar.Header
		body []byte
	}
	var entries []entry
	tr := tar.NewReader(bytes.NewReader(raw))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		must(t, err)
		body, err := io.ReadAll(tr)
		must(t, err)
		entries = append(entries, entry{h, body})
	}
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, e := range slices.Backward(entries) {
		must(t, tw.WriteHeader(e.h))
		_, err := tw.Write(e.body)
		must(t, err)
	}
	must(t, tw.Close())
	return out.Bytes()
}

func mustThin(t *testing.T, raw []byte, arch string) []byte {
	t.Helper()
	out, err := Thin(raw, arch)
	must(t, err)
	return out
}
