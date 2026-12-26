package adscan

import (
	"archive/zip"
	"slices"
	"strings"
	"testing"
)

// Whatever a submission holds, the scan ends within its limits, and every
// finding points at its match in what it read: the file, or what it
// unpacked from it.
func FuzzScan(f *testing.F) {
	f.Add([]byte("fetch('https://googleads.g.doubleclick.net/pagead/id')"))
	f.Add([]byte("Lcom/applovin/sdk/AppLovinSdk;\x00_OBJC_CLASS_$_GADMobileAds"))
	f.Add([]byte("\x7fELF\x02\x01\x01\x00adservice.google.cn"))
	f.Add([]byte("line\nKSAdSDK hm.baidu.com\n\xff"))
	js := "x\n  https://hm.baidu.com/hm.js\nKSAdSDK\n"
	f.Add(zipOf(f, zip.Deflate, "lib/a.js", js, "com/qq/e/ads/A.class", "Lcom/qq/e/ads;"))
	f.Add(zipOf(f, zip.Store, "a.js", js))
	f.Add(zipOf(f, zip.Deflate, "in.zip", string(zipOf(f, zip.Store, "b.js", js))))
	f.Add(zipOf(f, zip.Deflate, "a.zip", string(zipOf(f, zip.Deflate, "b.zip", string(zipOf(f, zip.Deflate, "c.js", js))))))
	f.Add(zipOf(f, zip.Deflate, "zeros", string(make([]byte, 2<<20))))
	f.Add(gzipOf(f, "a.js", []byte(js)))
	f.Add(gzipOf(f, "", tarOf(f, "lib/a.js", js, "b.zip", string(zipOf(f, zip.Store, "c.js", js)))))
	f.Add(bz2Track)
	f.Add(rawZip(f, zip.FileHeader{Name: "a.js", Flags: 1}, js))
	f.Add([]byte("\xfd7zXZ\x00\x00\x04\xe6\xd6\xb4\x46"))
	f.Add(xzOf(f, []byte(js)))
	f.Add(xzOf(f, tarOf(f, "lib/a.js", js)))
	f.Add(xzWindow(f, xzOf(f, []byte(js)), 40))
	f.Add(xzIndexed(f, xzOf(f, []byte(js)), 1<<40))
	f.Add(slices.Concat(xzOf(f, []byte(js)), make([]byte, 4), xzOf(f, []byte(js))))
	f.Add(zstdOf(f, []byte(js), false))
	f.Add(zstdOf(f, []byte(strings.Repeat(js, 40000)), true))
	f.Add(zstdWindow(27, js))
	f.Add(zipOf(f, zip.Store, "a.js.br", string(brotliOf(f, []byte(js)))))
	f.Add(zipOf(f, 93, "a.js", js, "b.zip", string(zipOf(f, 95, "c.js", js))))
	f.Add([]byte("PK\x03\x04 and then no zip"))
	f.Add([]byte("\x1f\x8b\x08\x00"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		u := Default().unpacker()
		read := map[string][][]byte{}
		u.seen = func(name string, data []byte) { read[name] = append(read[name], data) }
		for _, fd := range u.file("x", raw, 0) {
			if fd.Kind == KindUnscanned {
				if !strings.HasPrefix(fd.File, "x") || fd.Match == "" {
					t.Fatalf("%+v", fd)
				}
				continue
			}
			want := strings.TrimSuffix(fd.Match, "*")
			if !slices.ContainsFunc(read[fd.File], func(data []byte) bool {
				return fd.Offset >= 0 && fd.Offset+len(want) <= len(data) &&
					strings.EqualFold(strings.ReplaceAll(string(data[fd.Offset:fd.Offset+len(want)]), "/", "."), want)
			}) {
				t.Fatalf("%+v: not in what the scan read of %s (%d pieces)", fd, fd.File, len(read[fd.File]))
			}
		}
		if u.left < 0 || u.members > MaxMembers {
			t.Fatalf("past the limits: %d left to unpack, %d members", u.left, u.members)
		}
	})
}
