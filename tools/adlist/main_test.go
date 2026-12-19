package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/adscan"
)

// A refresh reads a source in its usual forms and prints the list's
// domains it no longer has and its own under an entry's that the list
// lacks.
func TestRefresh(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#TITLE=test\n! a comment\n\n||x.ads.example.com^\n0.0.0.0 pixel.example.com\nADS.EXAMPLE.COM\nunrelated.org\nmetrics.shop.com.cn\nnot a domain\n"))
	}))
	defer ts.Close()
	domains, err := fetch(ts.URL)
	if err != nil || strings.Join(domains, " ") != "x.ads.example.com pixel.example.com ads.example.com unrelated.org metrics.shop.com.cn" {
		t.Fatalf("%q %v", domains, err)
	}
	l := &adscan.List{Entries: []adscan.Entry{
		{Name: "Example ads", Kind: adscan.KindAds, Domains: []string{"ads.example.com", "gone.example.net"}},
		{Name: "Shop tracking", Kind: adscan.KindTracking, Domains: []string{"stats.shop.com.cn", "adservice.example.*"}},
	}}
	gone, candidates := refresh(l, domains)
	want := map[string][]string{"Example ads": {"pixel.example.com"}, "Shop tracking": {"metrics.shop.com.cn"}}
	if strings.Join(gone, "; ") != "gone.example.net (Example ads); stats.shop.com.cn (Shop tracking)" || !reflect.DeepEqual(candidates, want) {
		t.Fatalf("gone %q, candidates %q", gone, candidates)
	}
	if r := report(gone, candidates); !strings.Contains(r, "    Shop tracking: metrics.shop.com.cn\n") || !strings.Contains(r, "    gone.example.net (Example ads)\n") {
		t.Fatalf("report:\n%s", r)
	}
	if r := report(nil, nil); r != "  nothing to review\n" {
		t.Fatalf("an empty report: %q", r)
	}
	if _, err := fetch(ts.URL + "/missing\x7f"); err == nil {
		t.Fatal("a bad address fetched")
	}
}

// A scan looks inside a release's archives, nested and gzipped, and says
// for each release what of each entry it matched and missed, then the
// URL hosts and Java packages nothing on the list covers.
func TestScanReleases(t *testing.T) {
	l := &adscan.List{Entries: []adscan.Entry{
		{Name: "Example ads", Kind: adscan.KindAds, Domains: []string{"ads.example.com", "gone.example.net"}, Markers: []string{"com.example.ads", "ExampleAdSdk"}},
		{Name: "Example stats", Kind: adscan.KindTracking, Markers: []string{"StatsKit"}},
	}}
	dir := t.TempDir()
	jar := zipOf(t, map[string]string{
		"com/example/ads/ExampleAdSdk.class": "\xca\xfe\xba\xbe\x00Lcom/example/ads/ExampleAdSdk;\x00https://cdn.ads.example.com/v1\x00https://api.vendor.test/x",
		"com/example/ads/Banner.class":       "\xca\xfe\xba\xbe\x00Lcom/example/ads/Banner;\x00https://cdn.ads.example.com/v2",
		"com/vendor/core/net/Http.class":     "\xca\xfe\xba\xbe\x00https://API.vendor.test/y",
	})
	aar := zipOf(t, map[string]string{"classes.jar": jar, "jni/arm64-v8a/libads.so": "\x7fELF\x00StatsKit\x00", "res/": ""})
	for name, raw := range map[string]string{
		"ads-android/ads-1.0.aar": aar,
		"stats-ios.tgz":           tgzOf(t, map[string]string{"Stats.xcframework/ios-arm64/Stats.framework/Stats": "\xcf\xfa\xed\xfe\x00StatsKitConfig\x00"}),
		"clean/readme.txt":        "nothing to see",
		".hidden":                 "StatsKit",
	} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := scanDir(adscan.New(l), dir)
	want := `ads-android: 4 files
  Example ads [ads]
    matched: ads.example.com (2), com.example.ads (2), ExampleAdSdk (1)
    missed:  gone.example.net
  Example stats [tracking]
    matched: StatsKit (1)
  URL hosts no entry covers: api.vendor.test (2)
  Java packages no marker covers: com.vendor.core.net (1)
clean: 1 files
  nothing on the list matched
stats-ios.tgz: 1 files
  Example stats [tracking]
    matched: StatsKit (1)
`
	if err != nil || got != want {
		t.Fatalf("%v\n%s\nwant\n%s", err, got, want)
	}
	if _, err := scanDir(adscan.New(l), filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing directory scanned")
	}
}

func zipOf(t *testing.T, files map[string]string) string {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := w.Create(name)
		if err == nil {
			_, err = f.Write([]byte(files[name]))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func tgzOf(t *testing.T, files map[string]string) string {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(files[name])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
