package shell

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// An app needing a newer platform than this system's is not installed,
// and one already installed (the system went back to an older slot) does
// not start; the broker does not hold an app to the level it declared.
func TestMinPlatform(t *testing.T) {
	c := &Core{cfg: Config{StateDir: t.TempDir()}, log: log.New(io.Discard, "", 0)}
	pack := func(level string) *pkg.Package {
		return &pkg.Package{Manifest: []byte(`{"id":"com.example.notes","name":"Notes","exec":"app"` + level + `}`),
			Files: []pkg.File{{Path: "app", Mode: 0o755}}}
	}
	for _, ok := range []string{"", `,"min_platform":0`, `,"min_platform":` + strconv.Itoa(ui.PlatformLevel)} {
		if _, err := c.checkPackage(pack(ok)); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	newer := tr.T("“%s” needs a newer system (platform level %d; this phone has %d)", "Notes", ui.PlatformLevel+1, ui.PlatformLevel)
	for bad, why := range map[string]string{
		`,"min_platform":` + strconv.Itoa(ui.PlatformLevel+1): newer,
		`,"min_platform":-1`:  "not a platform level",
		`,"min_platform":"1"`: "min_platform",
	} {
		if _, err := c.checkPackage(pack(bad)); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v, want %q", bad, err, why)
		}
	}
	installed := &App{M: &Manifest{ID: "com.example.notes", Name: "Notes", MinPlatform: ui.PlatformLevel + 1, installed: true}}
	if err := c.verifyInstalled(installed); err == nil || err.Error() != newer {
		t.Errorf("an installed app needing level %d started: %v", ui.PlatformLevel+1, err)
	}
	for cap, level := range ui.CapLevels {
		if _, served := capPerms[cap]; !served && level <= ui.PlatformLevel {
			t.Errorf("%s (level %d) is not served", cap, level)
		}
	}
	for cap := range capPerms {
		if _, ok := ui.CapLevels[cap]; !ok {
			t.Errorf("%s is served but has no level in ui.CapLevels", cap)
		}
	}
}

// An app whose manifest needs a capability version this phone does not
// serve (a newer one, or none such) is not installed, and one installed
// does not start; a version served, @1 written out or not, installs.
func TestManifestCapabilities(t *testing.T) {
	c := &Core{cfg: Config{StateDir: t.TempDir()}, log: log.New(io.Discard, "", 0)}
	pack := func(caps string) *pkg.Package {
		return &pkg.Package{Manifest: []byte(`{"id":"com.example.music","name":"Music","exec":"app","min_platform":2,"capabilities":` + caps + `}`),
			Files: []pkg.File{{Path: "app", Mode: 0o755}}}
	}
	for _, ok := range []string{`[]`, `["media.list@2"]`, `["media.list","media.list@1","clipboard.set"]`} {
		if _, err := c.checkPackage(pack(ok)); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, need := range []string{"media.list@3", "no.such", "media.list@02"} {
		want := tr.T("“%s” needs %s, which this phone does not have (platform level %d)", "Music", need, ui.PlatformLevel)
		if _, err := c.checkPackage(pack(`["clipboard.set","` + need + `"]`)); err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", need, err, want)
		}
	}
	installed := &App{M: &Manifest{ID: "com.example.music", Name: "Music", MinPlatform: 2, Capabilities: []string{"media.list@3"}, installed: true}}
	if err := c.verifyInstalled(installed); err == nil || !strings.Contains(err.Error(), "media.list@3") {
		t.Errorf("an installed app needing media.list@3 started: %v", err)
	}
}

// A system app's manifest holds to what a package's must (capabilities this
// platform has, none above its min_platform) and declares every capability
// version above 1 its code calls.
func TestSystemManifestCapabilities(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "ui", "caps.go"))
	if err != nil {
		t.Fatal(err)
	}
	versioned := map[*regexp.Regexp]string{}
	for _, m := range regexp.MustCompile(`(Cap\w+)\s*=\s*"([a-z.]+@\d+)"`).FindAllStringSubmatch(string(src), -1) {
		versioned[regexp.MustCompile(`\bui\.`+m[1]+`\b`)] = m[2]
	}
	manifests, _ := filepath.Glob(filepath.Join("..", "apps", "*", "manifest.json"))
	if len(versioned) == 0 || len(manifests) == 0 {
		t.Fatalf("%d versioned capability constants, %d system manifests", len(versioned), len(manifests))
	}
	for _, mf := range manifests {
		var m Manifest
		raw, err := os.ReadFile(mf)
		if err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if err == nil {
			err = ui.CheckCapabilities(m.Capabilities, m.MinPlatform)
		}
		if err != nil || m.MinPlatform > ui.PlatformLevel {
			t.Errorf("%s (min_platform %d): %v", mf, m.MinPlatform, err)
			continue
		}
		code, _ := filepath.Glob(filepath.Join(filepath.Dir(mf), "*.go"))
		for _, f := range code {
			body, err := os.ReadFile(f)
			if err != nil || strings.HasSuffix(f, "_test.go") {
				continue
			}
			for use, capability := range versioned {
				if use.Match(body) && !slices.Contains(m.Capabilities, capability) {
					t.Errorf("%s calls %s; its manifest does not declare it", f, capability)
				}
			}
		}
	}
}

// An app learns the system's platform level from its environment, to use a
// capability newer than the level it declared where the system has it.
func TestAppsKnowThePlatform(t *testing.T) {
	if !alone(t) {
		return
	}
	r := newHostileRig(t, map[string]string{})
	a := r.launch(probeID)
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", a.proc.Pid))
	if err != nil {
		t.Fatal(err)
	}
	want := ui.EnvPlatform + "=" + strconv.Itoa(ui.PlatformLevel)
	if !slices.Contains(strings.Split(string(raw), "\x00"), want) {
		t.Fatalf("the app's environment has no %s", want)
	}
	r.c.kill(a)
	r.ended(a, 5*time.Second)
}
