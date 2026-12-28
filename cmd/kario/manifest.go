package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/jsrt"
	"github.com/kario-os/kario/pkg"
	"github.com/kario-os/kario/ui"
)

// A manifest's problems, by the field they are about ("permissions.camera",
// "purposes.location", "privacy", ""), so that Kario Studio's manifest
// editor shows each beside its field. kario build, the installer and the
// store's review apply the same rules (those of packages ui and pkg); the
// store's own come on top with -store (22-developer-api.md §9.2). The
// editor asks kario manifest check rather than having its own.
type problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Icons the Shell draws: a PNG beside manifest.json of at most this size.
const (
	maxIconBytes = 512 << 10
	maxIconSide  = 256
)

func (m *manifest) problems() []problem {
	var out []problem
	add := func(field, format string, args ...any) {
		out = append(out, problem{field, fmt.Sprintf(format, args...)})
	}
	if err := ui.CheckAppID(m.ID); err != nil {
		add("id", "%v", err)
	}
	if strings.TrimSpace(m.Name) == "" {
		add("name", "the app needs a name")
	}
	if m.Runtime != jsrt.Runtime {
		add("runtime", `a TypeScript app's manifest says "runtime": %q`, jsrt.Runtime)
	}
	if m.Main != "" && m.Main != jsrt.DefaultMain {
		add("main", `"main" is %q, the module kario build writes`, jsrt.DefaultMain)
	}
	if m.Exec != "" {
		add("exec", `a TypeScript app has no "exec"`)
	}
	if len(m.Granted) > 0 {
		add("granted", `"granted" is for the system image only`)
	}
	if m.MinPlatform < 0 || m.MinPlatform > ui.PlatformLevel {
		add("min_platform", "min_platform %d: a platform level up to %d, the newest this SDK knows", m.MinPlatform, ui.PlatformLevel)
	}
	if err := ui.CheckCapabilities(m.Capabilities, m.MinPlatform); err != nil {
		add("capabilities", "%v", err)
	}
	if err := jsrt.CheckNativeNames(m.Native); err != nil {
		add("native", "%v", err)
	}
	for _, p := range m.Permissions {
		_, runtime := ui.RuntimePerms[p]
		_, declared := ui.DeclaredPerms[p]
		if !runtime && !declared {
			add("permissions."+p, "permission %q: not one an app can declare", p)
		}
		// The store's review wants keepalive's purpose too.
		if (runtime || p == ui.PermKeepalive) && strings.TrimSpace(m.Purposes[p]) == "" {
			add("purposes."+p, "permission %q needs a purpose: why the app asks for it (purposes)", p)
		}
	}
	if p, q := ui.MissingPerm(m.Permissions); p != "" {
		add("permissions."+p, "permission %q needs %q too", p, q)
	}
	purposes := make([]string, 0, len(m.Purposes))
	for p := range m.Purposes {
		purposes = append(purposes, p)
	}
	sort.Strings(purposes)
	for _, p := range purposes {
		if !slices.Contains(m.Permissions, p) {
			add("purposes."+p, "a purpose for %q, which the app does not declare", p)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(m.Purposes[p])); n == 0 || n > ui.MaxPurpose {
			add("purposes."+p, "the purpose for %q is 1–%d characters", p, ui.MaxPurpose)
		}
	}
	if err := ui.CheckPrivacy(m.Privacy, m.Permissions); err != nil {
		add("privacy", "%v", err)
	}
	if err := ui.CheckCommands(m.Commands, ui.HasSystemWord); err != nil {
		add("commands", "%v", err)
	}
	if err := ui.CheckIntents(m.Intents); err != nil {
		add("intents", "%v", err)
	}
	if err := pkg.CheckLinks(m.Links); err != nil {
		add("links", "%v", err)
	}
	if err := ui.CheckNFCCards(m.NFC, m.Permissions, offeredLang); err != nil {
		add("nfc", "%v", err)
	}
	if err := ui.CheckSE(m.SEAIDs, m.Permissions); err != nil {
		add("se_aids", "%v", err)
	}
	r := i18n.DefaultAppTextRules()
	r.MaxPurpose = ui.MaxPurpose
	r.Settings = map[string]int{}
	for _, s := range m.Settings {
		r.Settings[s.Key] = len(s.Choices)
	}
	r.Permissions = m.Permissions
	for _, c := range m.Commands {
		r.Commands = append(r.Commands, c.ID)
	}
	for _, d := range m.Intents {
		r.Intents = append(r.Intents, d.Action)
	}
	for _, a := range m.NotifyActions {
		r.NotifyActions = append(r.NotifyActions, a.ID)
	}
	if err := i18n.CheckAppText(m.Lang, m.Locales, r); err != nil {
		field := "locales"
		if strings.HasPrefix(err.Error(), "lang ") {
			field = "lang"
		}
		add(field, "%v", err)
	}
	return out
}

// storeProblems are what the Kario store's review refuses besides, which a
// sideloaded app need not meet (-store). The store takes an update of an
// app it published without a privacy label for a while (appstore's
// PrivacyGrace); -store wants the label of every app with network access.
func (m *manifest) storeProblems() []problem {
	var out []problem
	add := func(field string, err error) {
		if err != nil {
			out = append(out, problem{field, err.Error()})
		}
	}
	add("id", ui.CheckStoreID(m.ID))
	add("version", ui.CheckStoreVersion(m.Version))
	add("filing", ui.CheckFiling(m.Filing))
	if m.Privacy == nil && ui.NeedsPrivacy(m.Permissions) {
		out = append(out, problem{"privacy", "no privacy label, which the Kario store requires of an app with network access: " + ui.PrivacyHint(m.Permissions)})
	}
	return out
}

func offeredLang(lang string) bool {
	return slices.ContainsFunc(i18n.Languages(), func(l i18n.Language) bool { return l.ID == lang })
}

// iconProblem is what build would say of the manifest's icon_image in dir.
func iconProblem(dir, name string) *problem {
	if name == "" {
		return nil
	}
	if filepath.Base(name) != name {
		return &problem{"icon_image", fmt.Sprintf("icon_image %q: a file beside manifest.json", name)}
	}
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return &problem{"icon_image", fmt.Sprintf("icon_image %s: no such file beside manifest.json", name)}
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || len(raw) > maxIconBytes || cfg.Width > maxIconSide || cfg.Height > maxIconSide {
		return &problem{"icon_image", fmt.Sprintf("icon_image %s: a PNG of at most %d KB and %d×%d", name, maxIconBytes>>10, maxIconSide, maxIconSide)}
	}
	return nil
}

// importProblem is what build would say of the named imports from "kario"
// of the code in dir (a project's src/main.ts, else a built app's main.js)
// against min_platform. Code that does not bundle is build's to report.
func importProblem(dir string, minPlatform int) *problem {
	code, err := os.ReadFile(filepath.Join(dir, jsrt.DefaultMain))
	if _, statErr := os.Stat(filepath.Join(dir, "src", "main.ts")); statErr == nil {
		code, _, err = bundle(dir, filepath.Join(dir, "build", jsrt.DefaultMain), buildOptions{})
	}
	if err != nil {
		return nil
	}
	if err := ui.CheckImports(karioImports(code), minPlatform); err != nil {
		return &problem{"min_platform", err.Error()}
	}
	return nil
}

// permInfo is a permission an app can declare, as the editor offers it.
type permInfo struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	// Runtime: the user is asked on first use, and the manifest says why
	// (purposes); the others are granted with the installation.
	Runtime bool `json:"runtime"`
	// Data is the kind of data it opens, which a privacy label of an app
	// with network access has to account for.
	Data string `json:"data,omitempty"`
}

// manifestSchema is what the manifest editor lays its form out from.
type manifestSchema struct {
	Runtime     string            `json:"runtime"`
	Main        string            `json:"main"`
	Permissions []permInfo        `json:"permissions"`
	MaxPurpose  int               `json:"max_purpose"`
	PrivacyData []string          `json:"privacy_data"`
	PrivacyUses []string          `json:"privacy_uses"`
	NetPerm     string            `json:"net_permission"`
	Languages   []string          `json:"languages"`
	Limits      i18n.AppTextRules `json:"limits"`
	// PlatformLevel is the newest min_platform the SDK knows.
	PlatformLevel int `json:"platform_level"`
}

func schema() manifestSchema {
	s := manifestSchema{Runtime: jsrt.Runtime, Main: jsrt.DefaultMain, MaxPurpose: ui.MaxPurpose, PrivacyData: ui.PrivacyData,
		PrivacyUses: ui.LabelUses, NetPerm: ui.PermNet, Limits: i18n.DefaultAppTextRules(), PlatformLevel: ui.PlatformLevel}
	s.Limits.MaxPurpose = ui.MaxPurpose
	for name, label := range ui.RuntimePerms {
		s.Permissions = append(s.Permissions, permInfo{Name: name, Label: label, Runtime: true, Data: ui.PermData[name]})
	}
	for name, label := range ui.DeclaredPerms {
		s.Permissions = append(s.Permissions, permInfo{Name: name, Label: label})
	}
	sort.Slice(s.Permissions, func(i, j int) bool {
		a, b := s.Permissions[i], s.Permissions[j]
		if a.Runtime != b.Runtime {
			return a.Runtime
		}
		return a.Name < b.Name
	})
	for _, l := range i18n.Languages() {
		s.Languages = append(s.Languages, l.ID)
	}
	return s
}

// manifestReport is kario manifest check -json.
type manifestReport struct {
	OK       bool           `json:"ok"`
	Problems []problem      `json:"problems"`
	Schema   manifestSchema `json:"schema"`
}

// checkManifest checks a manifest: a project directory's, a manifest.json,
// or (path "-") the one on stdin, whose icon and code are looked for in
// dir (Kario Studio's unsaved manifest); without dir there are none. store
// adds the store's own rules (storeProblems).
func checkManifest(path, dir string, store bool, stdin io.Reader) (manifestReport, error) {
	var raw []byte
	var err error
	if dir != "" {
		st, statErr := os.Stat(dir)
		switch {
		case path != "-":
			return manifestReport{}, errors.New("-dir is for a manifest on stdin (-)")
		case statErr != nil || !st.IsDir():
			return manifestReport{}, fmt.Errorf("-dir %s: not a directory", dir)
		}
	}
	switch st, statErr := os.Stat(path); {
	case path == "-":
		raw, err = io.ReadAll(stdin)
	case statErr == nil && st.IsDir():
		dir = path
		raw, err = os.ReadFile(filepath.Join(path, "manifest.json"))
	default:
		dir = filepath.Dir(path)
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return manifestReport{}, err
	}
	rep := manifestReport{Problems: []problem{}, Schema: schema()}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		rep.Problems = append(rep.Problems, problem{"", "manifest.json: " + err.Error()})
		return rep, nil
	}
	rep.Problems = append(rep.Problems, m.problems()...)
	if store {
		rep.Problems = append(rep.Problems, m.storeProblems()...)
	}
	if dir != "" {
		if p := iconProblem(dir, m.IconImage); p != nil {
			rep.Problems = append(rep.Problems, *p)
		}
		if p := importProblem(dir, m.MinPlatform); p != nil {
			rep.Problems = append(rep.Problems, *p)
		}
	}
	rep.OK = len(rep.Problems) == 0
	return rep, nil
}

// errSilent fails a command that has already said why.
var errSilent = errors.New("")

// manifestCommand is kario manifest check: the problems, one a line, or the
// report as JSON; it fails when there are any.
func manifestCommand(path, dir string, asJSON, store bool, stdin io.Reader, stdout io.Writer) error {
	rep, err := checkManifest(path, dir, store, stdin)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		for _, p := range rep.Problems {
			fmt.Fprintln(stdout, "manifest.json: "+p.Message)
		}
		if rep.OK {
			fmt.Fprintln(stdout, "manifest.json: OK")
		}
	}
	if !rep.OK {
		return errSilent
	}
	return nil
}
