package shell

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/keyset"
	"github.com/kario-os/kario/keystore"
	"github.com/kario-os/kario/ota"
	"github.com/kario-os/kario/ota/bootstate"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/wire"
)

func TestUpdateStatus(t *testing.T) {
	dir := t.TempDir()
	c := &Core{}
	c.update.slots = dir
	c.update.rauc = "true" // any command on PATH stands in for rauc
	if s := c.updateStatus(); s.Supported || s.Version != shownVersion() {
		t.Fatalf("without the state partition: %+v", s)
	}
	if err := os.WriteFile(filepath.Join(dir, "boot"), []byte("slot=b\ngood=a\ntries=3\nbooted=a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := c.updateStatus()
	if !s.Supported || s.Slot != "a" || s.Good != "a" || s.Pending != "b" || s.State != "idle" {
		t.Fatalf("after an install: %+v", s)
	}
	c.update.rauc = "no-such-rauc"
	if c.updateStatus().Supported {
		t.Fatal("supported without rauc")
	}
}

func TestFetchOffer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/updates/latest.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.7","size":123,"url":"phone.raucb",
			"deltas":[{"from":"0.6","from_root_hash":"ab","url":"delta/0.6.raucb","size":5},{"from":"0.5","url":""}],"delta":{"from":"0.1","url":"x"}}`))
	}))
	defer srv.Close()
	o, err := fetchOffer(srv.URL+"/updates/latest.json", nil, "", time.Now())
	if err != nil || o.Version != "0.7" || o.URL != srv.URL+"/updates/phone.raucb" {
		t.Fatalf("%+v %v", o, err)
	}
	// Incremental bundles relative to latest.json too; the choice is the phone's.
	if len(o.Deltas) != 1 || o.Deltas[0].URL != srv.URL+"/updates/delta/0.6.raucb" || o.Deltas[0].FromRootHash != "ab" || o.Delta != nil {
		t.Fatalf("deltas %+v, delta %+v", o.Deltas, o.Delta)
	}
	if _, err := fetchOffer(srv.URL+"/none/latest.json", nil, "", time.Now()); err == nil {
		t.Fatal("a missing manifest was accepted")
	}
}

// With the update server's key configured, latest.json must be signed,
// recent, and not older than what the phone already saw.
func TestSignedOffer(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"version":"0.8.0","url":"phone.raucb"}`)
	issued := time.Now().Add(-time.Hour).Unix()
	sign := func(w http.ResponseWriter, at int64, b []byte) {
		w.Header().Set("X-Offer-Issued", strconv.FormatInt(at, 10))
		w.Header().Set("X-Offer-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(priv, ota.OfferMessage(at, b))))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good/latest.json":
			sign(w, issued, body)
		case "/older/latest.json":
			sign(w, issued-60, body)
		case "/stale/latest.json":
			sign(w, time.Now().Add(-8*24*time.Hour).Unix(), body)
		case "/tampered/latest.json":
			sign(w, issued, body)
			_, _ = w.Write([]byte(`{"version":"9.9.9","url":"evil.raucb"}`))
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	seen := filepath.Join(t.TempDir(), "update-issued")
	if _, err := fetchOffer(srv.URL+"/unsigned/latest.json", keyset.Set{pub}, seen, time.Now()); err == nil {
		t.Fatal("an unsigned latest.json was accepted")
	}
	if o, err := fetchOffer(srv.URL+"/good/latest.json", keyset.Set{pub}, seen, time.Now()); err != nil || o.Version != "0.8.0" {
		t.Fatalf("signed: %+v %v", o, err)
	}
	for _, path := range []string{"/older/", "/stale/", "/tampered/"} {
		if _, err := fetchOffer(srv.URL+path+"latest.json", keyset.Set{pub}, seen, time.Now()); err == nil {
			t.Errorf("%s latest.json was accepted", path)
		}
	}
}

// The update server's key rotated (11-platform-architecture.md §15.1), as
// the phone's PHONE_UPDATE_KEY file has it: the image with the old key and
// the next one takes latest.json signed with either; the image with the old
// one alone refuses the next key's; the image after the old key's
// retirement refuses the old key's. The family key file reads the same way.
func TestOfferKeyRotation(t *testing.T) {
	oldPub, oldKey, _ := ed25519.GenerateKey(rand.Reader)
	nextPub, nextKey, _ := ed25519.GenerateKey(rand.Reader)
	body := []byte(`{"version":"0.8.0","url":"phone.raucb"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := oldKey
		if strings.HasPrefix(r.URL.Path, "/next/") {
			key = nextKey
		}
		issued := time.Now().Unix()
		_ = ota.SignHeaders(w.Header(), key, issued, ota.OfferMessage(issued, body))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	dir := t.TempDir()
	image := func(name string, keys ...ed25519.PublicKey) keyset.Set {
		path := filepath.Join(dir, name+".pub")
		if err := os.WriteFile(path, []byte(keyset.Set(keys).String()), 0o644); err != nil {
			t.Fatal(err)
		}
		set, err := updateServerKey(path)
		if err != nil || len(set) != len(keys) {
			t.Fatalf("%s: %v", name, err)
		}
		if fam, err := familyKey(path); err != nil || fam.String() != set.String() {
			t.Fatalf("%s as the family key: %v", name, err)
		}
		return set
	}
	before, overlap, after := image("before", oldPub), image("overlap", oldPub, nextPub), image("after", nextPub)
	for name, c := range map[string]struct {
		keys   keyset.Set
		server string
		ok     bool
	}{
		"old image, old key":     {before, "old", true},
		"old image, next key":    {before, "next", false},
		"both keys, old key":     {overlap, "old", true},
		"both keys, next key":    {overlap, "next", true},
		"old key retired, next":  {after, "next", true},
		"old key retired, old":   {after, "old", false},
		"old key retired, again": {after, "next", true},
	} {
		_, err := fetchOffer(srv.URL+"/"+c.server+"/latest.json", c.keys, filepath.Join(t.TempDir(), "seen"), time.Now())
		if c.ok != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "not signed by the update server's key") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The update check and the calendar's fetch name the keys of the image
// (X-Offer-Trusts), so that a server rotating its key can sign for a
// phone that missed the image with the next key; an image without keys
// names none. The phone still checks the signature by its own keys only.
func TestOfferTrustsSent(t *testing.T) {
	oldPub, oldKey, _ := ed25519.GenerateKey(rand.Reader)
	nextPub, _, _ := ed25519.GenerateKey(rand.Reader)
	offer := []byte(`{"version":"0.8.0","url":"phone.raucb"}`)
	calendar := []byte(`{"format": "kario-holidays/1", "regions": {}}`)
	var mu sync.Mutex
	sent := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := path.Base(r.URL.Path)
		mu.Lock()
		sent[file] = r.Header.Values(ota.HeaderTrusts)
		mu.Unlock()
		issued := time.Now().Unix()
		body, msg := offer, ota.OfferMessage(issued, offer)
		if file == ota.HolidaysFile {
			body, msg = calendar, ota.DataMessage(ota.HolidaysFile, issued, calendar)
		}
		_ = ota.SignHeaders(w.Header(), oldKey, issued, msg)
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	old, next := keyset.ID(oldPub), keyset.ID(nextPub)
	for name, c := range map[string]struct {
		keys keyset.Set
		want []string
		ok   bool
	}{
		"both keys":      {keyset.Set{oldPub, nextPub}, []string{old + "," + next}, true},
		"next key first": {keyset.Set{nextPub, oldPub}, []string{next + "," + old}, true},
		"old key":        {keyset.Set{oldPub}, []string{old}, true},
		"next key":       {keyset.Set{nextPub}, []string{next}, false},
		"no keys":        {nil, nil, true},
	} {
		mu.Lock()
		clear(sent)
		mu.Unlock()
		dir := t.TempDir()
		_, oerr := fetchOffer(srv.URL+"/latest.json", c.keys, filepath.Join(dir, "seen"), time.Now())
		_, herr := fetchHolidayFile(srv.URL+"/"+ota.HolidaysFile, c.keys, filepath.Join(dir, ota.HolidaysFile), time.Now())
		if c.ok != (oerr == nil) || c.ok != (herr == nil) {
			t.Errorf("%s: latest.json %v, holidays.json %v", name, oerr, herr)
		}
		mu.Lock()
		for _, file := range []string{"latest.json", ota.HolidaysFile} {
			if got, ok := sent[file]; !ok || !slices.Equal(got, c.want) {
				t.Errorf("%s: %s asked with %s %q, want %q", name, file, ota.HeaderTrusts, got, c.want)
			}
		}
		mu.Unlock()
	}
}

// A phone takes the incremental bundle made from its own slot image (root
// hash) or, where the server names no root hash, from its release version.
func TestPickDelta(t *testing.T) {
	ab, cd := strings.Repeat("ab", 32), strings.Repeat("cd", 32)
	deltas := []updateDelta{
		{From: "0.7.0", URL: "by-version"},
		{From: "0.7.1", FromRootHash: ab, URL: "by-image"},
		{From: "0.6.0", FromRootHash: cd, URL: "dev-image"},
	}
	for _, c := range []struct {
		version, root, want string
	}{
		{"0.7.0", "", "by-version"},
		{"0.7.1", ab, "by-image"},
		{"0.7.1", strings.ToUpper(ab), "by-image"},
		{"0.7.1", "", ""},                       // the server says which image; the phone cannot tell
		{"0.6.0", strings.Repeat("ef", 32), ""}, // the version of a delta, another image
		{"0.6 (prototype)", cd, "dev-image"},
		{"0.6 (prototype)", "", ""}, // a development build is no release version
		{"0.5.0", cd, "dev-image"},
	} {
		got := ""
		if d := pickDelta(deltas, c.version, c.root); d != nil {
			got = d.URL
		}
		if got != c.want {
			t.Errorf("%s %s: %q, want %q", c.version, c.root, got, c.want)
		}
	}
	if pickDelta(nil, "0.7.0", ab) != nil {
		t.Error("a delta out of none")
	}
}

func TestRunningRootHash(t *testing.T) {
	dir := t.TempDir()
	if runningRootHash(dir) != "" {
		t.Fatal("a root hash without a state partition")
	}
	desc := "data_blocks=2\nhash_offset=8192\nsalt=00ff\nroot_hash=" + strings.Repeat("5a", 32) + "\n"
	_ = os.WriteFile(filepath.Join(dir, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "rootfs_b.verity"), []byte(desc), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "rootfs_a.verity"), []byte(strings.Replace(desc, "5a", "11", -1)), 0o644)
	if got := runningRootHash(dir); got != strings.Repeat("5a", 32) {
		t.Fatalf("root hash %q", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "rootfs_b.verity"), []byte("root_hash=nothing"), 0o644)
	if runningRootHash(dir) != "" {
		t.Fatal("a root hash from a malformed descriptor")
	}
}

// bundleNames is the bundles of rauc's URLs, one a line, whether through
// the shell's proxy or not.
func bundleNames(urls string) string {
	f := strings.Fields(urls)
	for i := range f {
		f[i] = path.Base(f[i])
	}
	return strings.Join(f, "\n")
}

// proxyToken is the random part of the install proxy's URL.
var proxyToken = regexp.MustCompile(`/[0-9a-f]{16}/`)

// The incremental bundle installs first; when it does not (another
// version, a damaged payload), the full bundle does. RAUC reads each
// bundle through the install proxy, under a random hex path that reads
// "bad" in about one URL of 300: the fake rauc goes by the bundle's name.
// Before, it failed the incremental bundle that works, or the full one,
// which then waited 30 s to be tried again.
func TestInstallDelta(t *testing.T) {
	dir := t.TempDir()
	rauc, calls := filepath.Join(dir, "rauc"), filepath.Join(dir, "calls")
	writeScript(t, rauc, "#!/bin/sh\necho \"$2\" >> "+calls+"\ncase \"${2##*/}\" in bad-*) echo 'failed to run slot hook' >&2; exit 1;; esac\n")
	for _, tc := range []struct{ name, token string }{{"the proxy's path", ""}, {"a proxy path reading bad", "/0bad0bad0bad0bad/"}} {
		t.Run(tc.name, func(t *testing.T) {
			lg := testLog(t)
			install := func(delta string) (string, string) {
				_ = os.Remove(calls)
				c := updateCore(t, rauc)
				c.log = log.New(lg, "", 0)
				if tc.token != "" {
					c.update.install = func(url string, line func(string)) (string, error) {
						if !proxyToken.MatchString(url) {
							return "", fmt.Errorf("not through the proxy: %s", url)
						}
						return raucInstall(rauc, proxyToken.ReplaceAllString(url, tc.token), line)
					}
				}
				st, _ := installOffer(t, c, delta)
				raw, _ := os.ReadFile(calls)
				if st == nil {
					return bundleNames(string(raw)), "to be tried again at " + c.update.retryAt.Format(time.TimeOnly)
				}
				return bundleNames(string(raw)), st.State
			}
			if got, st := install("delta.raucb"); got != "delta.raucb" || st != "installed" {
				t.Fatalf("incremental: rauc installed %q, %s", got, st)
			}
			if got, st := install("bad-delta.raucb"); got != "bad-delta.raucb\nfull.raucb" || st != "installed" {
				t.Fatalf("incremental failing: rauc installed %q, %s", got, st)
			}
			if got, st := install(""); got != "full.raucb" || st != "installed" {
				t.Fatalf("full: rauc installed %q, %s", got, st)
			}
		})
	}
}

// Release notes come in the user's language where latest.json has them
// (zh-Hant falling back to zh-Hans), else as the server wrote them; the
// status carries only the chosen ones.
func TestOfferNotes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.8.0","url":"phone.raucb","notes":"Faster start",
			"notes_l10n":{"zh-Hans":"hans","es":"Arranque rapido","zh-Hant":" "}}`))
	}))
	defer srv.Close()
	o, err := fetchOffer(srv.URL+"/latest.json", nil, "", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"en": "Faster start", "es": "Arranque rapido", "zh-Hans": "hans", "zh-Hant": "hans", "xx": "Faster start"} {
		if got := offerNotes(o, lang); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
	if got := offerNotes(&updateOffer{Notes: "only"}, "es"); got != "only" {
		t.Errorf("no translations: %q", got)
	}
	c := updateCore(t, "true")
	c.update.offer = o
	old := i18n.Lang()
	i18n.SetLang("es")
	t.Cleanup(func() { i18n.SetLang(old) })
	if a := c.updateStatus().Available; a == nil || a.Notes != "Arranque rapido" || a.NotesL10n != nil || o.Notes != "Faster start" {
		t.Fatalf("status offers %+v (offer kept as %+v)", a, o)
	}
}

func TestHeldRollout(t *testing.T) {
	pct := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		o      updateOffer
		bucket int
		held   bool
	}{
		{updateOffer{}, 9999, false},
		{updateOffer{Rollout: pct(0)}, 0, true},
		{updateOffer{Rollout: pct(10)}, 999, false},
		{updateOffer{Rollout: pct(10)}, 1000, true},
		{updateOffer{Rollout: pct(100)}, 9999, false},
		{updateOffer{Rollout: pct(100), Paused: true}, 0, true},
	} {
		if got := held(&c.o, c.bucket) != ""; got != c.held {
			t.Errorf("%+v at bucket %d: held %v", c.o, c.bucket, got)
		}
	}
	core := &Core{cfg: Config{StateDir: t.TempDir()}}
	_ = os.MkdirAll(filepath.Join(core.cfg.StateDir, "shell"), 0o700)
	if a, b := core.updateBucket(), core.updateBucket(); a != b || a < 0 || a >= 10000 {
		t.Fatalf("bucket %d then %d", a, b)
	}
}

// The rollout Settings draws: the share now and this phone's turn, which
// is past the share exactly when the version is held; none for a version
// every phone gets or a paused one.
func TestRolloutOf(t *testing.T) {
	pct := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		o      updateOffer
		bucket int
		want   string
	}{
		{updateOffer{}, 0, "none"},
		{updateOffer{Rollout: pct(100)}, 0, "none"},
		{updateOffer{Rollout: pct(10), Paused: true}, 0, "none"},
		{updateOffer{Version: "9.1", Rollout: pct(10)}, 3742, "9.1 10 38"},
		{updateOffer{Version: "9.1", Rollout: pct(10)}, 999, "9.1 10 10"},
		{updateOffer{Version: "9.1", Rollout: pct(12.5)}, 1240, "9.1 12.5 12.5"},
		{updateOffer{Version: "9.1", Rollout: pct(12.5)}, 1250, "9.1 12.5 13"},
		{updateOffer{Version: "9.1", Rollout: pct(0)}, 0, "9.1 0 1"},
	} {
		r := rolloutOf(&c.o, c.bucket)
		got := "none"
		if r != nil {
			got = fmt.Sprintf("%s %g %g", r.Version, r.Share, r.Turn)
			if held := held(&c.o, c.bucket) != ""; held != (r.Turn > r.Share) {
				t.Errorf("%+v at %d: held %v, turn %g of %g", c.o, c.bucket, held, r.Turn, r.Share)
			}
		}
		if got != c.want {
			t.Errorf("%+v at %d: %s, want %s", c.o, c.bucket, got, c.want)
		}
	}
}

// Buckets are drawn evenly, so a rollout of 50% reaches half the phones
// (a 16-bit number modulo 10000 drew 0 to 5535 seven times in 65536 and
// the rest six: 53.4%). Where the bucket cannot be kept ("shell" a file),
// each call draws anew.
func TestUpdateBucketEven(t *testing.T) {
	core := &Core{cfg: Config{StateDir: t.TempDir()}}
	_ = os.WriteFile(filepath.Join(core.cfg.StateDir, "shell"), nil, 0o600)
	const draws = 20000
	low := 0
	for range draws {
		b := core.updateBucket()
		if b < 0 || b >= 10000 {
			t.Fatalf("bucket %d", b)
		}
		if b < 5000 {
			low++
		}
	}
	// Even: 0.5, its standard deviation 0.0035 over 20000 draws.
	if share := float64(low) / draws; share < 0.485 || share > 0.515 {
		t.Fatalf("%.3f of the buckets under 5000", share)
	}
}

// A release is offered only what comes after it.
func TestReleaseVersion(t *testing.T) {
	for v, release := range map[string]bool{"0.8.0": true, "1.2": true, "0.8.0-rc1": true, "0.6 (prototype)": false, shownVersion(): false, "": false, "delta": false} {
		if releaseVersion.MatchString(v) != release {
			t.Errorf("releaseVersion(%q) = %v", v, !release)
		}
	}
}

func TestVersionNewer(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{
		{"0.8.0", "0.7.0", true},
		{"0.7.0", "0.7.0", false},
		{"0.7.0", "0.8.0", false},
		{"0.10.0", "0.9.2", true},
		{"0.8", "0.8.0", false},
		{"0.8.1", "0.8", true},
		{"0.8.0", "0.8.0-rc1", true},
		{"0.8.0-rc2", "0.8.0-rc1", true},
		{"0.8.0-rc1", "0.8.0", false},
		{"1.0.0", "0.99.99", true},
	} {
		if got := versionNewer(c.a, c.b); got != c.newer {
			t.Errorf("versionNewer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestRaucError(t *testing.T) {
	for out, want := range map[string]string{
		"signature verification failed: unable to get local issuer certificate":                 tr.T("The update's signature is not trusted; it was not installed"),
		"Compatible mismatch: Expected 'kario-qemuarm64' but bundle manifest has 'kario-other'": tr.T("This update is not for this device"),
		"Failed to download bundle https://example/phone.raucb":                                 tr.T("Downloading the update failed"),
		"Version mismatch: Expected at least '0.8.0' but bundle manifest has '0.7.0'":           tr.T("This update is older than the system on the phone and cannot be installed"),
		"no space left on device": tr.T("Installation failed"),
		"Error while writing status file: Failed to write file: No space left on device": tr.T("Installation failed"),
		"Failed to open output file/device /dev/vda5 failed: Device or resource busy":    tr.T("Installation failed"),
	} {
		if got := raucError(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

// RAUC prints the progress of every step ("NN% <step>", then " done." or
// " failed.") before its error. A step that went well says nothing of why
// the install failed: every install verifies the signature.
func TestRaucErrorProgress(t *testing.T) {
	head := "installing\n  0% Installing\n  0% Determining slot states\n 20% Determining slot states done.\n 20% Checking bundle\n 20% Verifying signature\n"
	checked := head + " 40% Verifying signature done.\n 40% Checking bundle done.\n"
	copying := checked + " 40% Updating slots\n 40% Checking slot rootfs.1\n 46% Checking slot rootfs.1 done.\n 46% Copying image to rootfs.1\n 70% Copying image to rootfs.1 failed.\n 70% Updating slots failed.\n100% Installing failed.\n"
	broken := copying + "LastError: Installation error: Failed updating slot rootfs.1: Input/output error\n"
	for out, want := range map[string]string{
		head + " 20% Verifying signature failed.\n 20% Checking bundle failed.\n100% Installing failed.\nLastError: signature verification failed: unable to get local issuer certificate\n":                       tr.T("The update's signature is not trusted; it was not installed"),
		checked + "100% Installing failed.\nLastError: Compatible mismatch: Expected 'kario-qemuarm64' but bundle manifest has 'kario-other-device'\nInstalling `http://10.0.2.2:8789/otherdevice.raucb` failed\n": tr.T("This update is not for this device"),
		checked + "100% Installing failed.\nLastError: Failed mounting bundle: Input/output error\nInstalling `http://10.0.2.2:8789/corrupt.raucb` failed\n":                                                       tr.T("The update is damaged; it was not installed"),
		broken: tr.T("The update is damaged; it was not installed"),
		copying + "LastError: Installation error: Failed updating slot rootfs.1: no chunk with required hash [5f0c9a1e] found\n": tr.T("The update is damaged; it was not installed"),
		broken + "The download stopped: the update server does not give the bundle (EOF)\n":                                      tr.T("Downloading the update failed"),
	} {
		if got := raucError(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

// RAUC failing to write the slot for a cause it names: the image larger
// than the slot (RAUC measures it before writing; a write past the end is
// out of space), or the slot's storage failing a write or a sync. Each
// says what the user can do; before, all of them read "Installation
// failed", and an I/O error writing the slot "The update is damaged". The
// bundle not read (dm-verity, the stream) is still damaged, an error
// writing RAUC's status file is not the slot's, and what RAUC does not name
// keeps the generic text, its detail in the log.
func TestRaucSlotWriteError(t *testing.T) {
	copying := "installing\n 40% Verifying signature done.\n 40% Checking bundle done.\n 40% Updating slots\n 46% Copying image to rootfs.1\n 70% Copying image to rootfs.1 failed.\n 70% Updating slots failed.\n100% Installing failed.\n"
	slot := copying + "LastError: Installation error: Failed updating slot rootfs.1: "
	tooLarge := tr.T("This update is larger than the phone's system partition, so it was not installed. Freeing storage does not help; wait for a corrected update.")
	storage := tr.T("The phone's storage failed while the update was written; the current system is unchanged. Restart the phone and install again; if it fails again, have the phone checked.")
	for out, want := range map[string]string{
		slot + "Slot (1073741824 bytes) is too small for image (1258291200 bytes).\n":                      tooLarge,
		slot + "Image size (1258291200 bytes) is larger than size-limit (1073741824 bytes).\n":             tooLarge,
		slot + "No space left on device\n":                                                                 tooLarge,
		slot + "Failed to copy data: Error writing to file descriptor: No space left on device\n":          tooLarge,
		slot + "Failed to copy data: Error writing to file descriptor: Input/output error\n":               storage,
		slot + "Syncing content to disk failed: Input/output error\n":                                      storage,
		slot + "Syncing content to slot failed: Input/output error\n":                                      storage,
		slot + "Failed to copy data: Error reading from file: Input/output error\n":                        tr.T("The update is damaged; it was not installed"),
		copying + "LastError: Error while writing status file: Failed to write: No space left on device\n": tr.T("Installation failed"),
		slot + "Written size (4096) != image size (8192)\n":                                                tr.T("Installation failed"),
	} {
		if got := raucError(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

// A slot RAUC cannot write is neither a download to try again nor a
// damaged bundle to ask the server about: the install fails at once and
// says why.
func TestSlotWriteNotRetried(t *testing.T) {
	for _, tc := range []struct{ name, rauc, want string }{
		{"too large", "echo 'LastError: Installation error: Failed updating slot rootfs.1: Slot (1073741824 bytes) is too small for image (1258291200 bytes).' >&2; exit 1",
			tr.T("This update is larger than the phone's system partition, so it was not installed. Freeing storage does not help; wait for a corrected update.")},
		{"storage", "echo 'LastError: Installation error: Failed updating slot rootfs.1: Failed to copy data: Error writing to file descriptor: Input/output error' >&2; exit 1",
			tr.T("The phone's storage failed while the update was written; the current system is unchanged. Restart the phone and install again; if it fails again, have the phone checked.")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rauc, calls := fakeRauc(t, dir, tc.rauc, tc.rauc)
			c := updateCore(t, rauc)
			c.update.slots = dir
			_ = os.WriteFile(filepath.Join(dir, "boot"), []byte("slot=a\ngood=a\ntries=0\nbooted=a\n"), 0o644)
			st, err := installOffer(t, c, "")
			if st == nil || err == nil || st.State != "failed" || st.Error != tc.want || !c.update.retryAt.IsZero() {
				t.Fatalf("answered %+v, %v (retry at %v)", st, err, c.update.retryAt)
			}
			if raw, _ := os.ReadFile(calls); strings.Count(string(raw), "\n") != 1 {
				t.Fatalf("rauc ran for %q", raw)
			}
		})
	}
}

func TestUpdateOutcome(t *testing.T) {
	for boot, want := range map[string]string{
		"slot=b\ngood=a\ntries=2\nbooted=b\n": "",         // on trial
		"slot=b\ngood=b\ntries=0\nbooted=b\n": "good",     // marked good
		"slot=a\ngood=a\ntries=0\nbooted=a\n": "rollback", // tries spent
	} {
		if st, ok := bootstate.Parse([]byte(boot)); !ok || updateOutcome(st, "b") != want {
			t.Errorf("%q: %q, want %q", boot, updateOutcome(st, "b"), want)
		}
	}
}

// The storage left the boot state empty or damaged: the Shell reads its
// copy (before, nothing: no slot, no install pending, no verdict, and the
// full bundle for want of the running slot's root hash), and with both
// damaged the slot running, never a guess.
func TestUpdateStatusFromTheBootStateCopy(t *testing.T) {
	dir := t.TempDir()
	c := &Core{}
	c.update.slots, c.update.rauc = dir, "true"
	_ = os.WriteFile(filepath.Join(dir, "boot"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "boot.bak"), bootstate.Format(bootstate.State{Slot: "b", Good: "a", Tries: 3, Booted: "a"}), 0o644)
	desc := "data_blocks=2\nhash_offset=8192\nsalt=00ff\nroot_hash=" + strings.Repeat("5a", 32) + "\n"
	_ = os.WriteFile(filepath.Join(dir, "rootfs_a.verity"), []byte(desc), 0o644)
	if s := c.updateStatus(); !s.Supported || s.Slot != "a" || s.Good != "a" || s.Pending != "b" {
		t.Fatalf("from the copy: %+v", s)
	}
	if got := runningRootHash(dir); got != strings.Repeat("5a", 32) {
		t.Fatalf("root hash %q", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "boot.bak"), bootstate.Format(bootstate.State{Slot: "b", Good: "b", Booted: "b"}), 0o644)
	if boot, _, _ := bootstate.Read(dir); updateOutcome(boot, "b") != ota.OutcomeGood {
		t.Fatalf("the verdict from the copy: %+v", boot)
	}
	_ = os.WriteFile(filepath.Join(dir, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=a\nmd5=0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "boot.bak"), []byte("slot=b\ngo"), 0o644)
	if s := c.updateStatus(); !s.Supported || s.Slot != "a" || s.Good != "" || s.Pending != "" {
		t.Fatalf("both damaged: %+v", s)
	}
	if boot, _, _ := bootstate.Read(dir); updateOutcome(boot, "b") != ota.OutcomeRollback {
		t.Fatalf("both damaged, running a: %+v", boot)
	}
}

// The verdict goes to the server the update came from, signed by the
// device's keystore for ota.ReportApp over the report's fields.
func TestReportUpdate(t *testing.T) {
	got := make(chan ota.Report, 1)
	url := reportServer(t, func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		if r.URL.Path == "/updates/report" && json.NewDecoder(r.Body).Decode(&rep) == nil {
			got <- rep
		}
	})
	dir, run := t.TempDir(), t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(run, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Nonce string }
		_ = json.Unmarshal(params, &p)
		return ks.Attest(p.App, p.Nonce, "")
	})
	c := &Core{cfg: Config{StateDir: dir, RunDir: run}, log: log.New(io.Discard, "", 0), ev: make(chan func(), 16)}
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	c.update.slots, c.update.rauc = dir, "true"
	_ = os.MkdirAll(filepath.Join(dir, "shell"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "boot"), []byte("slot=b\ngood=b\ntries=0\nbooted=b\n"), 0o644)
	c.rememberInstall(updateReport{Version: "0.7", Slot: "b", Server: url + "/updates"})
	c.reportUpdate()
	// The report's goroutine writes the report and then the day report
	// (fsyncs, seconds each on a busy disk) into the test's directory.
	select {
	case rep := <-got:
		roots, _ := keystore.LoadRootPub(keystore.RootPubPath(dir))
		if rep.Version != "0.7" || rep.Outcome != "good" || rep.Kind != "" || ota.VerifyReport(rep, roots) != nil {
			t.Fatalf("reported %+v", rep)
		}
	case <-time.After(raceScale * time.Minute):
		t.Fatal("nothing reported")
	}
	for end := time.Now().Add(raceScale * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(c.reportPath()); os.IsNotExist(err) {
			var day updateReport
			raw, _ := os.ReadFile(c.dayReportPath())
			if json.Unmarshal(raw, &day) != nil || day.Kind != ota.KindDay || day.GoodAt.IsZero() {
				t.Fatalf("no day report waiting: %s", raw)
			}
			return
		}
	}
	t.Fatal("the report was kept a minute after the server took it")
}

// A day after a good install the phone reports again, signed, with the app
// crashes recorded since (a phone off meanwhile sends it at its next start).
func TestDayReport(t *testing.T) {
	got := make(chan ota.Report, 1)
	url := reportServer(t, func(w http.ResponseWriter, r *http.Request) {
		var rep ota.Report
		if json.NewDecoder(r.Body).Decode(&rep) == nil {
			got <- rep
		}
	})
	dir, run := t.TempDir(), t.TempDir()
	ks, err := keystore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	go wire.Serve(filepath.Join(run, svc.KeystoredSock), func(method string, params json.RawMessage) (any, error) {
		var p struct{ App, Nonce string }
		_ = json.Unmarshal(params, &p)
		return ks.Attest(p.App, p.Nonce, "")
	})
	c := &Core{cfg: Config{StateDir: dir, RunDir: run}, log: log.New(io.Discard, "", 0)}
	c.broker = &broker{c: c, clients: map[string]*wire.Client{}}
	c.update.slots, c.update.rauc = dir, "true"
	_ = os.MkdirAll(filepath.Join(dir, "shell"), 0o700)
	goodAt := time.Now().Add(-25 * time.Hour)
	crashes, _ := json.Marshal([]CrashRecord{{Time: goodAt.Add(-time.Hour), App: "a"}, {Time: goodAt.Add(time.Hour), App: "a"}, {Time: goodAt.Add(2 * time.Hour), App: "b"}})
	_ = os.WriteFile(c.crashFile(), crashes, 0o600)
	day, _ := json.Marshal(updateReport{Version: "0.7", Server: url, Outcome: ota.OutcomeGood, Kind: ota.KindDay, GoodAt: goodAt})
	_ = os.WriteFile(c.dayReportPath(), day, 0o600)
	c.reportDay()
	select {
	case rep := <-got:
		roots, _ := keystore.LoadRootPub(keystore.RootPubPath(dir))
		if rep.Kind != ota.KindDay || rep.Crashes != 2 || ota.VerifyReport(rep, roots) != nil {
			t.Fatalf("day report %+v", rep)
		}
	case <-time.After(raceScale * time.Minute):
		t.Fatal("no day report")
	}
	for end := time.Now().Add(raceScale * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(c.dayReportPath()); os.IsNotExist(err) {
			return
		}
	}
	t.Fatal("the day report was kept a minute after the server took it")
}
