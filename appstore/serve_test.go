package appstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
)

const mapsID = "org.example.maps"

// mapsApp packs version of a native program with the files given (path:
// content) beside its manifest, which extra adds to.
func mapsApp(t *testing.T, dev pkg.Developer, version string, files map[string][]byte, extra map[string]any) []byte {
	t.Helper()
	dir := t.TempDir()
	m := map[string]any{"id": mapsID, "name": "Maps", "version": version, "exec": "phone-app-x"}
	maps.Copy(m, extra)
	manifest, _ := json.Marshal(m)
	files = maps.Clone(files)
	files["manifest.json"] = manifest
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		mode := os.FileMode(0o644)
		if name == "phone-app-x" {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, mode); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := pkg.Build(dir, dev)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// smallMaps is a version of some hundred KB whose program and library for
// each architecture change with the version, its tiles with tiles.
func smallMaps(t *testing.T, dev pkg.Developer, version, tiles string, extra map[string]any) []byte {
	lib := func(arch string) []byte { return bytes.Repeat([]byte(arch+" "+version+" "), 4000) }
	return mapsApp(t, dev, version, map[string][]byte{
		"phone-app-x":          []byte("#!/bin/sh\n# maps " + version + "\n"),
		"lib/arm64/libmaps.so": lib(pkg.ArchARM64), "lib/x86_64/libmaps.so": lib(pkg.ArchX86_64),
		"tiles/world.bin": bytes.Repeat([]byte("tiles "+tiles+" "), 30000),
	}, extra)
}

// noise is n bytes that do not compress, the same for the same seed.
func noise(seed string, n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8(sha256.Sum256([]byte(seed))).Read(b)
	return b
}

// bigMaps is a version of mib MiB: the program a tenth, the library for
// each architecture a fifth, and ten tiles; from one version to the next
// the program, the libraries and the first tile change.
func bigMaps(t *testing.T, dev pkg.Developer, version string, mib int) []byte {
	size := mib << 20
	files := map[string][]byte{
		"phone-app-x":           noise("program "+version, size/10),
		"lib/arm64/libmaps.so":  noise("arm64 "+version, size/5),
		"lib/x86_64/libmaps.so": noise("x86_64 "+version, size/5),
	}
	for i := range 10 {
		seed := fmt.Sprint("tile ", i)
		if i == 0 {
			seed += " " + version
		}
		files[fmt.Sprintf("tiles/%d.bin", i)] = noise(seed, size/2/10)
	}
	return mapsApp(t, dev, version, files, nil)
}

// publishMaps submits a version, which the staff pass when it waits for
// them.
func publishMaps(t *testing.T, ts *httptest.Server, version string, raw []byte) {
	t.Helper()
	code, st := submit(t, ts, raw)
	if code != 200 {
		t.Fatalf("%s: %d", version, code)
	}
	if st == "pending_review" {
		if code := call(t, "POST", ts.URL+"/v1/admin/reviews/"+mapsID+"/"+version, token, map[string]string{}, nil); code != 200 {
			t.Fatalf("review of %s: %d", version, code)
		}
	}
}

// get sends method for the maps app's version, the query after it, with
// the headers h: the response and its body.
func get(t *testing.T, ts *httptest.Server, method, version, query string, h map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+"/v1/packages/"+mapsID+"/"+version+query, nil)
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, body
}

// madeBefore is what a download of version got when each request made its
// own from the packages in the store's dir: the delta from from thinned for
// arch when it was the smaller, else the package thinned for arch ("":
// whole), and whether it was the delta.
func madeBefore(t *testing.T, dir, version, from, arch string) ([]byte, bool) {
	t.Helper()
	path := func(v string) string { return filepath.Join(dir, "packages", mapsID, v+".phoneapp") }
	thin := func(raw []byte) []byte {
		if arch == "" {
			return raw
		}
		if th, err := pkg.Thin(raw, arch); err == nil {
			return th
		}
		return raw
	}
	newRaw, err := os.ReadFile(path(version))
	if err != nil {
		t.Fatal(err)
	}
	served := thin(newRaw)
	if oldRaw, err := os.ReadFile(path(from)); err == nil && from != "" && from != version {
		if delta, err := pkg.MakeDelta(oldRaw, newRaw); err == nil {
			if delta = thin(delta); len(delta) < len(served) {
				return delta, true
			}
		}
	}
	return served, false
}

// What a download gets, made once and kept, is byte for byte what each
// request made for itself before: the delta thinned for the device's
// architecture when that is the smaller, else the thinned package, or the
// whole one for a device that says no architecture; the files kept are
// those bytes too.
func TestServedAsMadeBefore(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	check := func(version string, wantDeltas int) {
		t.Helper()
		served := filepath.Join(srv.dir, "packages", mapsID, version+".served")
		deltas := 0
		for _, from := range []string{"", "1.0", "1.1"} {
			for _, arch := range []string{"", pkg.ArchARM64, pkg.ArchX86_64} {
				q := "?from=" + from + "&arch=" + arch
				want, isDelta := madeBefore(t, srv.dir, version, from, arch)
				for range 2 {
					res, body := get(t, ts, "GET", version, q, nil)
					if res.StatusCode != 200 || !bytes.Equal(body, want) || (res.Header.Get("X-Phoneapp-Delta") != "") != isDelta {
						t.Errorf("%s%s: %d, %d bytes of %d, delta %q (want %v)", version, q, res.StatusCode, len(body), len(want), res.Header.Get("X-Phoneapp-Delta"), isDelta)
					}
				}
				if arch != "" {
					thin, _ := madeBefore(t, srv.dir, version, "", arch)
					if kept, err := os.ReadFile(filepath.Join(served, arch+".phoneapp")); err != nil || !bytes.Equal(kept, thin) {
						t.Errorf("%s thinned for %s: kept %d bytes of %d, %v", version, arch, len(kept), len(thin), err)
					}
				}
				if isDelta {
					deltas++
					name := "from-" + from + "-" + arch + ".delta"
					if arch == "" {
						name = "from-" + from + "-all.delta"
					}
					if kept, err := os.ReadFile(filepath.Join(served, name)); err != nil || !bytes.Equal(kept, want) {
						t.Errorf("%s%s: kept delta %d bytes of %d, %v", version, q, len(kept), len(want), err)
					}
				}
			}
		}
		if deltas != wantDeltas {
			t.Errorf("%s: %d downloads were deltas, want %d", version, deltas, wantDeltas)
		}
	}
	publishMaps(t, ts, "1.0", smallMaps(t, dev, "1.0", "a", nil))
	publishMaps(t, ts, "1.1", smallMaps(t, dev, "1.1", "a", nil))
	check("1.1", 3)
	// Every file of 1.2 changed: a delta would be the larger.
	publishMaps(t, ts, "1.2", smallMaps(t, dev, "1.2", "b", nil))
	check("1.2", 0)
}

// Downloads answer Range and HEAD requests: a range is exactly those bytes
// of what the download gets, a HEAD says its length and sends none.
func TestServedRangeAndHead(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	publishMaps(t, ts, "1.0", smallMaps(t, dev, "1.0", "a", nil))
	publishMaps(t, ts, "1.1", smallMaps(t, dev, "1.1", "a", nil))
	for _, c := range []struct{ from, arch string }{{"1.0", pkg.ArchARM64}, {"1.0", ""}, {"", pkg.ArchX86_64}, {"", ""}} {
		q := "?from=" + c.from + "&arch=" + c.arch
		want, isDelta := madeBefore(t, srv.dir, "1.1", c.from, c.arch)
		n := len(want)
		for _, r := range []struct {
			header      string
			first, last int
		}{{"bytes=100-1099", 100, 1099}, {fmt.Sprintf("bytes=%d-", n-10), n - 10, n - 1}} {
			res, body := get(t, ts, "GET", "1.1", q, map[string]string{"Range": r.header})
			if res.StatusCode != 206 || !bytes.Equal(body, want[r.first:r.last+1]) || (res.Header.Get("X-Phoneapp-Delta") != "") != isDelta ||
				res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", r.first, r.last, n) {
				t.Errorf("%s %s: %d %q, %d bytes, delta %q", q, r.header, res.StatusCode, res.Header.Get("Content-Range"), len(body), res.Header.Get("X-Phoneapp-Delta"))
			}
		}
		res, body := get(t, ts, "HEAD", "1.1", q, nil)
		if res.StatusCode != 200 || len(body) != 0 || res.ContentLength != int64(n) || (res.Header.Get("X-Phoneapp-Delta") != "") != isDelta {
			t.Errorf("HEAD %s: %d, length %d of %d, %d bytes sent, delta %q", q, res.StatusCode, res.ContentLength, n, len(body), res.Header.Get("X-Phoneapp-Delta"))
		}
	}
}

// What was made for a version's downloads goes with it: when a newer
// version takes its place in the catalogue and when its app is taken
// down; the deltas from a version go when its package does (the staff
// reject it). The store's next start makes everything again.
func TestServedFilesGoWithTheirVersion(t *testing.T) {
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	served := func(version string) string { return filepath.Join(srv.dir, "packages", mapsID, version+".served") }
	kept := func(version string) []string {
		ents, _ := os.ReadDir(served(version))
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		return names
	}
	download := func(version, query string) {
		t.Helper()
		if res, _ := get(t, ts, "GET", version, query, nil); res.StatusCode != 200 {
			t.Fatalf("%s%s: %d", version, query, res.StatusCode)
		}
	}
	left := func() []string {
		dirs, _ := filepath.Glob(filepath.Join(srv.dir, "packages", "*", "*.served"))
		return dirs
	}
	publishMaps(t, ts, "1.0", smallMaps(t, dev, "1.0", "a", nil))
	publishMaps(t, ts, "1.1", smallMaps(t, dev, "1.1", "a", nil))
	download("1.1", "?arch=arm64&from=1.0")
	download("1.1", "?arch=x86_64")
	if got := kept("1.1"); !slices.Equal(got, []string{"arm64.phoneapp", "from-1.0-arm64.delta", "x86_64.phoneapp"}) {
		t.Fatalf("kept for 1.1: %v", got)
	}
	publishMaps(t, ts, "1.2", smallMaps(t, dev, "1.2", "a", nil))
	if _, err := os.Stat(served("1.1")); !os.IsNotExist(err) {
		t.Fatalf("1.1 left the catalogue, its files stay: %v", kept("1.1"))
	}
	download("1.2", "?arch=arm64&from=1.1")

	camera := map[string]any{"permissions": []string{"camera"}, "purposes": map[string]string{"camera": "Scan a street sign"}}
	if code, st := submit(t, ts, smallMaps(t, dev, "1.3", "a", camera)); code != 200 || st != "pending_review" {
		t.Fatalf("1.3: %d %s", code, st)
	}
	download("1.2", "?arch=arm64&from=1.3")
	if got := kept("1.2"); !slices.Equal(got, []string{"arm64.phoneapp", "from-1.1-arm64.delta", "from-1.3-arm64.delta"}) {
		t.Fatalf("kept for 1.2: %v", got)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/reviews/"+mapsID+"/1.3", token, map[string]string{"reject": "The camera's purpose is not explained"}, nil); code != 200 {
		t.Fatalf("reject 1.3: %d", code)
	}
	if got := kept("1.2"); !slices.Equal(got, []string{"arm64.phoneapp", "from-1.1-arm64.delta"}) {
		t.Fatalf("1.3's package went, kept for 1.2: %v", got)
	}

	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/"+mapsID, token, map[string]string{"reason": "Sends locations unlawfully"}, nil); code != 200 {
		t.Fatalf("takedown: %d", code)
	}
	if dirs := left(); len(dirs) != 0 {
		t.Fatalf("taken down, kept: %v", dirs)
	}
	if res, _ := get(t, ts, "GET", "1.2", "?arch=arm64", nil); res.StatusCode != 404 {
		t.Fatalf("a taken-down app downloaded: %d", res.StatusCode)
	}
	if code := call(t, "POST", ts.URL+"/v1/admin/takedowns/"+mapsID+"/withdraw", token, map[string]string{"reason": "The developer fixed it"}, nil); code != 200 {
		t.Fatalf("withdraw: %d", code)
	}
	download("1.2", "?arch=arm64")
	if got := kept("1.2"); !slices.Equal(got, []string{"arm64.phoneapp"}) {
		t.Fatalf("listed again, kept for 1.2: %v", got)
	}
	New(srv.dir, srv.store, token)
	if dirs := left(); len(dirs) != 0 {
		t.Fatalf("kept over a new start: %v", dirs)
	}
}

// Fifty phones downloading a 60 MiB app's new version at once (deltas and
// thinned packages for both architectures, the whole package) keep the
// store's heap within a bound far below the package, and allocate less
// than half of one together: each result is made once, a file at a time,
// and every download reads it from the disk. One download alone is
// measured first: it reads no package into memory either.
func TestDownloadsKeepTheHeapSmall(t *testing.T) {
	const mib, bound = 60, 30 << 20
	srv, ts := newServer(t)
	dev := developer(t, ts, "Alice", "91110108MA01ABCD2H")
	publishMaps(t, ts, "1.0", bigMaps(t, dev, "1.0", mib))
	publishMaps(t, ts, "1.1", bigMaps(t, dev, "1.1", mib))
	var queries []string
	want := map[string]string{}
	for _, from := range []string{"1.0", ""} {
		for _, arch := range []string{pkg.ArchARM64, pkg.ArchX86_64, ""} {
			q := "?from=" + from + "&arch=" + arch
			body, _ := madeBefore(t, srv.dir, "1.1", from, arch)
			queries, want[q] = append(queries, q), digest(body)
		}
	}
	fetch := func(q string) error {
		res, err := http.Get(ts.URL + "/v1/packages/" + mapsID + "/1.1" + q)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		h := sha256.New()
		if _, err := io.Copy(h, res.Body); err != nil {
			return fmt.Errorf("%s: %v", q, err)
		}
		if sum := hex.EncodeToString(h.Sum(nil)); res.StatusCode != 200 || sum != want[q] {
			return fmt.Errorf("%s: %d, sha256 %s, want %s", q, res.StatusCode, sum, want[q])
		}
		return nil
	}
	// measure is how far the heap grew above where it was after a
	// collection while f ran, and what f allocated.
	measure := func(f func()) (grew, allocated uint64) {
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		base, total, peak := ms.HeapAlloc, ms.TotalAlloc, ms.HeapAlloc
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			var ms runtime.MemStats
			tick := time.NewTicker(2 * time.Millisecond)
			defer tick.Stop()
			for {
				runtime.ReadMemStats(&ms)
				peak = max(peak, ms.HeapAlloc)
				select {
				case <-stop:
					return
				case <-tick.C:
				}
			}
		}()
		f()
		close(stop)
		<-done
		runtime.ReadMemStats(&ms)
		return peak - base, ms.TotalAlloc - total
	}
	mb := func(n uint64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
	grew, allocated := measure(func() {
		if err := fetch("?from=&arch="); err != nil {
			t.Error(err)
		}
	})
	if grew > bound || allocated > bound {
		t.Fatalf("one download of the whole %d MiB package: the heap grew by %s, %s allocated; want at most %s", mib, mb(grew), mb(allocated), mb(bound))
	}
	var mu sync.Mutex
	var errs []error
	grew, allocated = measure(func() {
		var wg sync.WaitGroup
		for i := range 50 {
			wg.Go(func() {
				if err := fetch(queries[i%len(queries)]); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}
			})
		}
		wg.Wait()
	})
	for _, err := range errs {
		t.Error(err)
	}
	t.Logf("50 downloads of a %d MiB package at once: the heap grew by %s at most, %s allocated", mib, mb(grew), mb(allocated))
	if grew > bound || allocated > bound {
		t.Fatalf("50 downloads: the heap grew by %s, %s allocated; want at most %s", mb(grew), mb(allocated), mb(bound))
	}
}
