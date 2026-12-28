package adscan

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// largestApp is the largest built-in app's files, as TestBuiltinsCarryNone
// takes them, and its directory.
func largestApp(b *testing.B) (string, map[string][]byte) {
	dirs, err := os.ReadDir("../apps")
	if err != nil {
		b.Fatal(err)
	}
	var best string
	var most map[string][]byte
	bestSize := 0
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		root := filepath.Join("../apps", d.Name())
		files, size := map[string][]byte{}, 0
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if p != root && (e.Name() == "node_modules" || e.Name() == "testdata" || strings.HasPrefix(e.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			files[filepath.ToSlash(rel)] = raw
			size += len(raw)
			return err
		})
		if err != nil {
			b.Fatal(err)
		}
		if size > bestSize {
			best, most, bestSize = root, files, size
		}
	}
	return best, most
}

func zipFiles(b *testing.B, files map[string][]byte) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		w, err := zw.Create(name)
		if err != nil {
			b.Fatal(err)
		}
		_, _ = w.Write(files[name])
	}
	if err := zw.Close(); err != nil {
		b.Fatal(err)
	}
	return buf.Bytes()
}

// The scan's cost, given in 33-app-guidelines.md §4.3: the largest
// built-in app as it is and zipped; a package at the 64 MB limit of text,
// clean and with a match at the end of each file; one whose zip unpacks to
// nearly the limit; a nested zip bomb; 16 MB of text in xz, zstd and
// brotli; a package of 99 xz, zstd and brotli bombs; bzip2, when the bzip2
// program is there to make it.
func BenchmarkScan(b *testing.B) {
	dir, app := largestApp(b)
	var all []byte
	for _, name := range slices.Sorted(maps.Keys(app)) {
		if raw := app[name]; utf8.Valid(raw) && bytes.IndexByte(raw, 0) < 0 {
			all = append(all, raw...)
		}
	}
	fill := func(n int) []byte {
		out := make([]byte, 0, n)
		for len(out) < n {
			k := min(len(all), n-len(out))
			for k > 0 && k < len(all) && !utf8.RuneStart(all[k]) {
				k--
			}
			if k == 0 {
				break
			}
			out = append(out, all[:k]...)
		}
		return out
	}
	match := "\nfetch('https://hm.baidu.com/hm.js');\n"
	text, matches, assets := map[string][]byte{}, map[string][]byte{}, map[string][]byte{}
	for i := range 16 {
		f := fill(4 << 20)
		text[fmt.Sprintf("t%02d.js", i)] = f
		matches[fmt.Sprintf("t%02d.js", i)] = append(fill(4<<20-len(match)), match...)
		if i < 15 {
			assets[fmt.Sprintf("a%02d.js", i)] = f
		}
	}
	zeros := map[string][]byte{}
	for i := range 16 {
		zeros[fmt.Sprintf("z%02d", i)] = make([]byte, 4<<20)
	}
	inner := zipFiles(b, zeros)
	bomb := map[string][]byte{}
	for i := range 16 {
		bomb[fmt.Sprintf("b%02d.zip", i)] = inner
	}
	cases := []struct {
		name  string
		files map[string][]byte
	}{
		{"largest-app", app},
		{"largest-app-zipped", map[string][]byte{"app.zip": zipFiles(b, app)}},
		{"64MB-text", text},
		{"64MB-text-matches", matches},
		{"60MB-in-a-zip", map[string][]byte{"assets.zip": zipFiles(b, assets)}},
		{"zip-bomb", map[string][]byte{"bomb.zip": zipFiles(b, bomb)}},
	}
	text16 := fill(16 << 20)
	nothing := make([]byte, 2<<20)
	packed := [][]byte{xzOf(b, nothing), zstdOf(b, nothing, true), brotliOf(b, nothing)}
	bombs := map[string][]byte{}
	for i := range 99 {
		bombs[fmt.Sprintf("b%02d%s", i, []string{".xz", ".zst", ".br"}[i%3])] = packed[i%3]
	}
	cases = append(cases, []struct {
		name  string
		files map[string][]byte
	}{
		{"16MB-xz", map[string][]byte{"data.js.xz": xzOf(b, text16)}},
		{"16MB-zstd", map[string][]byte{"data.js.zst": zstdOf(b, text16, true)}},
		{"16MB-brotli", map[string][]byte{"data.js.br": brotliOf(b, text16)}},
		{"99-bombs", bombs},
	}...)
	if _, err := exec.LookPath("bzip2"); err == nil {
		cmd := exec.Command("bzip2", "-9")
		cmd.Stdin = bytes.NewReader(fill(16 << 20))
		if out, err := cmd.Output(); err == nil {
			cases = append(cases, struct {
				name  string
				files map[string][]byte
			}{"16MB-bzip2", map[string][]byte{"data.js.bz2": out}})
		}
	}
	size := 0
	for _, raw := range app {
		size += len(raw)
	}
	b.Logf("largest built-in app: %s, %d files, %d bytes", dir, len(app), size)
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			size := 0
			for _, raw := range c.files {
				size += len(raw)
			}
			b.SetBytes(int64(size))
			b.ReportAllocs()
			found := 0
			for b.Loop() {
				found = len(Default().Files(c.files))
			}
			b.ReportMetric(float64(found), "findings")
		})
	}
}
