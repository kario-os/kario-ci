package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// licensesAsked is the next system.licenses request, the args it carries.
func (r *backupRig) licensesAsked() (ui.Msg, ui.LicensesArgs) {
	r.t.Helper()
	select {
	case m := <-r.asked:
		var args ui.LicensesArgs
		_ = json.Unmarshal(m.Args, &args)
		if m.Cap != ui.CapSystemLicenses {
			r.t.Fatalf("asked %s %s, want %s", m.Cap, m.Args, ui.CapSystemLicenses)
		}
		return m, args
	case <-time.After(3 * time.Second):
		r.t.Fatalf("no %s asked for", ui.CapSystemLicenses)
	}
	return ui.Msg{}, ui.LicensesArgs{}
}

func (r *backupRig) screen(id string) ui.Screen {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.screens[id]
}

// licenseRows are the projects a list page shows.
func licenseRows(s ui.Screen) []string {
	var ids []string
	for _, n := range s.Body {
		if strings.HasPrefix(n.ID, licensePage) {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

func testLicenses() ui.Licenses {
	kernel := make([]string, 20)
	for i := range kernel {
		kernel[i] = fmt.Sprintf("kernel-module-%02d", i)
	}
	return ui.Licenses{Entries: []ui.LicenseEntry{
		{Name: "busybox", Version: "1.37.0", License: "GPL-2.0-only & bzip2-1.0.4", Packages: []string{"busybox", "busybox-syslog"},
			Files: []ui.LicenseFile{{Name: "GPL-2.0-only", Size: 17983}, {Name: "LICENSE", Size: 18092}}},
		{Name: "firmware-qcom", Version: "1.0", License: "Qualcomm-Proprietary", Packages: []string{"firmware-qcom-adsp"}, Withheld: true},
		{Name: "linux-yocto", Version: "6.18", License: "GPL-2.0-only", Packages: kernel, Files: []ui.LicenseFile{{Name: "GPL-2.0-only", Size: 17983}}},
		{Name: "picotts", Version: "1.0+git", License: "Apache-2.0", Packages: []string{"libttspico-voice-en-us", "libttspico0"},
			Files: []ui.LicenseFile{{Name: "Apache-2.0", Size: 11358}, {Name: "lib/NOTICE", Size: 75, Notice: true}}},
	}}
}

// About phone's menu opens the licences (L) and the page still opens at
// its top.
func TestAboutOpensTheLicences(t *testing.T) {
	r := newBackupPagesRig(t)
	var s ui.Screen
	r.onApp(func() { s = r.p.aboutScreen() })
	noFocus(t, s)
	i := slices.IndexFunc(s.Actions, func(a ui.Action) bool { return a.ID == licensesPage })
	if i < 0 || s.Actions[i].Key != "l" || s.Actions[i].Label != tr.T("Open-source licences") || s.Center != "crashes" {
		t.Fatalf("About's actions %+v, OK runs %q", s.Actions, s.Center)
	}
}

// From About phone to a licence's text, as the user presses: the list as
// the system answers it, found as typed; a project's page, its packages
// and texts, the NOTICE file marked; a text as a document, a long one in
// parts; a vendor's firmware by its licence's name alone, its texts not
// asked for.
func TestLicensesPages(t *testing.T) {
	r := newBackupPagesRig(t)
	r.act(sdk.ActionEvent{Screen: "about", Action: licensesPage})
	m, args := r.licensesAsked()
	if args.Package != "" {
		t.Errorf("the list asked for the texts of %q", args.Package)
	}
	r.wait("the list's page, busy", func() bool { return r.top() == licensesPage && r.screens[licensesPage].Busy })
	list := testLicenses()
	r.answer(m, list, "")
	r.wait("the list", func() bool { return !r.screens[licensesPage].Busy && len(licenseRows(r.screens[licensesPage])) == 4 })
	s := r.screen(licensesPage)
	if find := node(s, "find"); s.Focus != "find" || find.Kind != ui.KindInput || !find.Live || find.Keyboard != ui.KeyboardURL {
		t.Errorf("the search field %+v, the focus on %q", find, s.Focus)
	}
	if n := node(s, "lic:libttspico-voice-en-us"); n.Title != "picotts" || n.Subtitle != "1.0+git · Apache-2.0" || n.Trailing != "2 packages" {
		t.Errorf("picotts's row %+v", n)
	}
	if n := node(s, "lic:firmware-qcom-adsp"); n.Title != "firmware-qcom" || n.Trailing != "" {
		t.Errorf("the firmware's row %+v", n)
	}
	if !strings.Contains(texts(s), "these 4 open-source projects (25 packages)") {
		t.Errorf("the page says %q", texts(s))
	}
	for _, c := range []struct {
		find string
		want []string
	}{
		{"PICO", []string{"lic:libttspico-voice-en-us"}},
		{"module-07", []string{"lic:kernel-module-00"}},
		{" gpl ", []string{"lic:busybox", "lic:kernel-module-00"}},
		{"proprietary", []string{"lic:firmware-qcom-adsp"}},
		{"nothing like it", nil},
		{"", []string{"lic:busybox", "lic:firmware-qcom-adsp", "lic:kernel-module-00", "lic:libttspico-voice-en-us"}},
	} {
		r.act(sdk.ActionEvent{Screen: licensesPage, Node: "find", Action: "changed", Value: c.find})
		r.wait(fmt.Sprintf("%q found", c.find), func() bool { return slices.Equal(licenseRows(r.screens[licensesPage]), c.want) })
		heading := fmt.Sprintf("\nFound (%d)\n", len(c.want))
		if c.find == "" {
			heading = "\nAll (4)\n"
		}
		if found := texts(r.screen(licensesPage)); !strings.Contains(found, heading) {
			t.Errorf("%q found: %q", c.find, found)
		}
	}

	pico := "lic:libttspico-voice-en-us"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: pico, Action: ui.ActionOpen})
	m, args = r.licensesAsked()
	if args.Package != "libttspico-voice-en-us" {
		t.Errorf("asked for the texts of %q", args.Package)
	}
	r.wait("picotts's page", func() bool { return r.top() == pico })
	s = r.screen(pico)
	for _, want := range []string{"Version: 1.0+git\n", "Licence: Apache-2.0\n", "Packages: libttspico-voice-en-us, libttspico0\n"} {
		if !strings.Contains(texts(s), want) {
			t.Errorf("picotts's page says %q, not %q", texts(s), want)
		}
	}
	text0, text1 := node(s, "lictext:libttspico-voice-en-us:0:0"), node(s, "lictext:libttspico-voice-en-us:1:0")
	if s.Title != "picotts" || text0.Title != "Apache-2.0" || text0.Subtitle != "" || text0.Trailing != bytesLabel(11358) ||
		text1.Title != "lib/NOTICE" || text1.Subtitle == "" || len(text1.Actions) != 1 || text1.Actions[0].ID != ui.ActionOpen {
		t.Errorf("picotts's page %q, its texts %+v and %+v", s.Title, text0, text1)
	}
	if !text0.Wrap || !text1.Wrap {
		t.Errorf("a text's path is cut where it is long: %+v, %+v", text0, text1)
	}
	apache := strings.Repeat("Licensed under the Apache License, Version 2.0 (the \"License\");\nyou may not use this file except in compliance with the License.\n\n", 300)
	notice := "Copyright (C) 2008-2009 SVOX AG, Baslerstr. 30, 8048 Zuerich, Switzerland\n"
	r.answer(m, ui.Licenses{Entries: list.Entries[3:], Texts: []string{apache, notice}}, "")

	r.act(sdk.ActionEvent{Screen: pico, Node: text1.ID, Action: ui.ActionOpen})
	r.wait("the NOTICE file", func() bool {
		s := r.screens[text1.ID]
		return r.top() == text1.ID && len(s.Body) == 1 && s.Body[0].Kind == ui.KindDoc && strings.Contains(s.Body[0].Text, "SVOX AG")
	})
	if s := r.screen(text1.ID); s.Title != "lib/NOTICE" || len(s.Actions) != 0 || s.Center != "" {
		t.Errorf("the NOTICE file's page %q, actions %+v, OK runs %q", s.Title, s.Actions, s.Center)
	}

	part2 := "lictext:libttspico-voice-en-us:0:1"
	r.act(sdk.ActionEvent{Screen: pico, Node: text0.ID, Action: ui.ActionOpen})
	r.wait("the licence's first part", func() bool { return r.top() == text0.ID && r.screens[text0.ID].Title == "Apache-2.0 (1 of 2)" })
	if s := r.screen(text0.ID); s.Center != "next" || len(s.Actions) != 1 || s.Actions[0].Key != "n" || !strings.HasPrefix(s.Body[0].Text, "Licensed under the Apache License\\, Version 2\\.0") {
		t.Errorf("the first part's actions %+v, OK runs %q, starting %.60q", s.Actions, s.Center, s.Body[0].Text)
	}
	r.act(sdk.ActionEvent{Screen: text0.ID, Action: "next"})
	r.wait("the second part", func() bool { return r.top() == part2 && r.screens[part2].Title == "Apache-2.0 (2 of 2)" })
	if s := r.screen(part2); s.Center != "" || len(s.Actions) != 1 || s.Actions[0].ID != "prev" {
		t.Errorf("the last part's actions %+v, OK runs %q", s.Actions, s.Center)
	}
	r.act(sdk.ActionEvent{Screen: part2, Action: "prev"})
	r.wait("the first part again", func() bool { return r.top() == text0.ID })

	fw := "lic:firmware-qcom-adsp"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: fw, Action: ui.ActionOpen})
	r.wait("the firmware's page", func() bool { return r.top() == fw })
	s = r.screen(fw)
	if !strings.Contains(texts(s), "Licence: Qualcomm-Proprietary\n") || !strings.Contains(texts(s), "only the licence's name is shown") ||
		slices.ContainsFunc(s.Body, func(n ui.Node) bool { return strings.HasPrefix(n.ID, licenseTextPage) }) {
		t.Errorf("the firmware's page %+v", s.Body)
	}
	r.none(200 * time.Millisecond)

	kernel := "lic:kernel-module-00"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: kernel, Action: ui.ActionOpen})
	if _, args = r.licensesAsked(); args.Package != "kernel-module-00" {
		t.Errorf("asked for the texts of %q", args.Package)
	}
	r.wait("the kernel's page", func() bool { return r.top() == kernel })
	if want := "Packages: kernel-module-00, kernel-module-01, kernel-module-02, kernel-module-03, kernel-module-04, kernel-module-05, kernel-module-06, kernel-module-07, kernel-module-08, kernel-module-09, kernel-module-10, kernel-module-11 and 8 more\n"; !strings.Contains(texts(r.screen(kernel)), want) {
		t.Errorf("the kernel's page says %q, not %q", texts(r.screen(kernel)), want)
	}
}

// The files the phone boots from beside its root file system: the
// bootloader's project (its Packages only those files' names, as the Shell
// gives them) names no package and counts none, the kernel's names its
// Image and device tree below its modules; a deployed file is found by
// its name.
func TestLicensesDeployedFiles(t *testing.T) {
	r := newBackupPagesRig(t)
	r.act(sdk.ActionEvent{Screen: "about", Action: licensesPage})
	m, _ := r.licensesAsked()
	list := testLicenses()
	list.Entries[2].Deployed = []string{"Image", "dtb/qcm6490-ref.dtb"}
	list.Entries = append([]ui.LicenseEntry{{Name: "abl-kario", Version: "1.0", License: "BSD-2-Clause-Patent",
		Packages: []string{"abl.elf"}, Deployed: []string{"abl.elf"}, Files: []ui.LicenseFile{{Name: "BSD-2-Clause-Patent", Size: 2500}}}},
		list.Entries...)
	r.answer(m, list, "")
	r.wait("the list", func() bool { return len(licenseRows(r.screens[licensesPage])) == 5 })
	s := r.screen(licensesPage)
	if n := node(s, "lic:abl.elf"); n.Title != "abl-kario" || n.Subtitle != "1.0 · BSD-2-Clause-Patent" || n.Trailing != "" {
		t.Errorf("the bootloader's row %+v", n)
	}
	if !strings.Contains(texts(s), "these 5 open-source projects (25 packages)") {
		t.Errorf("the page says %q", texts(s))
	}
	for _, c := range []struct {
		find string
		want []string
	}{
		{"qcm6490", []string{"lic:kernel-module-00"}},
		{"abl.elf", []string{"lic:abl.elf"}},
		{"", []string{"lic:abl.elf", "lic:busybox", "lic:firmware-qcom-adsp", "lic:kernel-module-00", "lic:libttspico-voice-en-us"}},
	} {
		r.act(sdk.ActionEvent{Screen: licensesPage, Node: "find", Action: "changed", Value: c.find})
		r.wait(fmt.Sprintf("%q found", c.find), func() bool { return slices.Equal(licenseRows(r.screens[licensesPage]), c.want) })
	}

	boot := "lic:abl.elf"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: boot, Action: ui.ActionOpen})
	if _, args := r.licensesAsked(); args.Package != "abl.elf" {
		t.Errorf("asked for the texts of %q", args.Package)
	}
	r.wait("the bootloader's page", func() bool { return r.top() == boot })
	s = r.screen(boot)
	if got := texts(s); strings.Contains(got, "Packages:") || !strings.Contains(got, "Licence: BSD-2-Clause-Patent\nNot in the root file system: abl.elf\n") {
		t.Errorf("the bootloader's page says %q", got)
	}
	if n := node(s, "lictext:abl.elf:0:0"); n.Title != "BSD-2-Clause-Patent" {
		t.Errorf("the bootloader's text %+v", n)
	}

	kernel := "lic:kernel-module-00"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: kernel, Action: ui.ActionOpen})
	r.licensesAsked()
	r.wait("the kernel's page", func() bool { return r.top() == kernel })
	if got := texts(r.screen(kernel)); !strings.Contains(got, " and 8 more\nNot in the root file system: Image, dtb/qcm6490-ref.dtb\n") {
		t.Errorf("the kernel's page says %q", got)
	}
}

// A system without the list says why on the page, and is asked again only
// when the page is opened again; so are a project's texts.
func TestLicensesRefused(t *testing.T) {
	r := newBackupPagesRig(t)
	none := "This system carries no list of its open-source licences"
	r.act(sdk.ActionEvent{Screen: "about", Action: licensesPage})
	m, _ := r.licensesAsked()
	r.answer(m, nil, none)
	r.wait("the refusal", func() bool {
		s := r.screens[licensesPage]
		return !s.Busy && texts(s) == none+"\n"
	})
	r.none(200 * time.Millisecond)
	r.act(sdk.ActionEvent{Screen: "about", Action: licensesPage})
	m, _ = r.licensesAsked()
	r.answer(m, testLicenses(), "")
	r.wait("the list", func() bool { return len(licenseRows(r.screens[licensesPage])) == 4 })

	pico, notice := "lic:libttspico-voice-en-us", "lictext:libttspico-voice-en-us:1:0"
	r.act(sdk.ActionEvent{Screen: licensesPage, Node: pico, Action: ui.ActionOpen})
	m, _ = r.licensesAsked()
	r.act(sdk.ActionEvent{Screen: pico, Node: notice, Action: ui.ActionOpen})
	r.wait("the text's page, busy", func() bool { return r.top() == notice && r.screens[notice].Busy })
	r.answer(m, nil, "No such package")
	r.wait("the text's refusal", func() bool { return texts(r.screens[notice]) == "No such package\n" })
	r.none(200 * time.Millisecond)
	r.act(sdk.ActionEvent{Screen: pico, Node: notice, Action: ui.ActionOpen})
	if _, args := r.licensesAsked(); args.Package != "libttspico-voice-en-us" {
		t.Errorf("asked again for the texts of %q", args.Package)
	}
}

// A page restored after Settings restarted asks for what it shows.
func TestLicensePagesRestored(t *testing.T) {
	r := newBackupPagesRig(t)
	id := "lictext:libttspico-voice-en-us:1:0"
	var s ui.Screen
	var ok bool
	r.onApp(func() {
		if s, ok = r.p.screenByID(id); ok {
			r.p.push(s)
		}
	})
	if !ok || s.ID != id || !s.Busy {
		t.Fatalf("restored %v: %+v", ok, s)
	}
	m, args := r.licensesAsked()
	m2, args2 := r.licensesAsked()
	if args.Package != "" || args2.Package != "libttspico-voice-en-us" {
		t.Fatalf("asked for %+v and %+v", args, args2)
	}
	r.answer(m, testLicenses(), "")
	r.answer(m2, ui.Licenses{Texts: []string{"Apache", "Copyright (C) 2008-2009 SVOX AG"}}, "")
	r.wait("the restored page", func() bool {
		s := r.screens[id]
		return s.Title == "lib/NOTICE" && len(s.Body) == 1 && strings.Contains(s.Body[0].Text, "SVOX AG")
	})
	for _, bad := range []string{"lictext:x", "lictext:x:1", "lictext:x:a:0", "lictext::-1:0"} {
		if _, _, _, ok := licenseTextID(bad); ok {
			t.Errorf("%q read as a text's page", bad)
		}
	}
}

var (
	docMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
	htmlTag     = regexp.MustCompile(`<[^>]*>`)
	plainTags   = regexp.MustCompile(`^(p|/p|br ?/?)$`)
)

// docWords renders Markdown as the system's documents do (GFM) and says
// the words a reader sees and any element other than paragraphs and line
// breaks.
func docWords(t *testing.T, md string) ([]string, []string) {
	t.Helper()
	var out bytes.Buffer
	if err := docMarkdown.Convert([]byte(md), &out); err != nil {
		t.Fatal(err)
	}
	var marks []string
	for _, tag := range htmlTag.FindAllString(out.String(), -1) {
		if !plainTags.MatchString(strings.Trim(tag, "<>")) {
			marks = append(marks, tag)
		}
	}
	return strings.Fields(html.UnescapeString(htmlTag.ReplaceAllString(out.String(), " "))), marks
}

// A licence's plain text reads as it is, nothing of it taken for Markdown;
// its paragraphs' lines join, but for short ones and the items of lists;
// a long one comes in parts between paragraphs.
func TestLicenseMarkdown(t *testing.T) {
	text := "                                 Apache License\r\n" +
		"                           Version 2.0, January 2004\r\n" +
		"                        http://www.apache.org/licenses/\r\n\r\n" +
		"   1. Definitions.\n\n" +
		"      \"License\" shall mean the terms and conditions for use, reproduction,\n" +
		"      and distribution as defined by Sections 1 through 9 of this document.\n\n" +
		"      (a) You must give any other recipients of the Work or\n" +
		"          Derivative Works a copy of this License; and\n" +
		"      (b) You must cause any modified files to carry prominent notices\n" +
		"          stating that You changed the files; and\n\f\n" +
		"# not a heading\n* not a list\n+ nor this\n> nor a quote\n---\n===\n" +
		"\tindented, not code\n" +
		"| a | b |\n|---|---|\n" +
		"<b>no html</b> &copy; &amp; `no code` _no_ *emphasis* ~~kept~~ [no](link) $x$ <http://x.org>\n" +
		"mail me@example.com or www.example.com, C:\\path\\* \\# 3 < 4 > 2\n"
	parts := licenseMarkdown(text)
	if len(parts) != 1 {
		t.Fatalf("%d parts", len(parts))
	}
	words, marks := docWords(t, parts[0])
	if want := strings.Fields(text); !slices.Equal(words, want) {
		t.Errorf("read as\n%q\nnot\n%q", words, want)
	}
	if marks != nil {
		t.Errorf("read as Markdown: %q in\n%s", marks, parts[0])
	}
	for _, want := range []string{
		"Apache License\\\nVersion 2\\.0\\, January 2004\\\nhttp\\:\\/\\/www\\.apache\\.org\\/licenses\\/\n\n1\\. Definitions\\.\n\n",
		"terms and conditions for use\\, reproduction\\,\nand distribution",
		"\\(a\\) You must give any other recipients of the Work or\nDerivative Works a copy of this License\\; and\\\n\\(b\\) You must",
	} {
		if !strings.Contains(parts[0], want) {
			t.Errorf("no %q in\n%s", want, parts[0])
		}
	}

	para := strings.Repeat("Permission is hereby granted, free of charge, to any person obtaining a copy\n", 20)
	long := strings.Repeat(para+"\n", 60)
	parts = licenseMarkdown(long)
	if len(parts) < 3 {
		t.Fatalf("%d bytes in %d parts", len(long), len(parts))
	}
	var all []string
	for i, part := range parts {
		if len(part) > licensePart || strings.HasPrefix(part, "\n") || strings.HasSuffix(part, "\n") {
			t.Errorf("part %d: %d bytes, starting %.20q, ending %q", i, len(part), part, part[max(len(part)-20, 0):])
		}
		words, _ := docWords(t, part)
		all = append(all, words...)
	}
	if !slices.Equal(all, strings.Fields(long)) {
		t.Errorf("the parts read %d words, not %d", len(all), len(strings.Fields(long)))
	}
	if got := licenseMarkdown(""); len(got) != 1 || got[0] != "" {
		t.Errorf("an empty text: %q", got)
	}
}
