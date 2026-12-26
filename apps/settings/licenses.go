package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// About phone › Open-source licences (24-sku-framework.md §8.5): the
// projects the system's software comes from, by the system's list
// (system.licenses), found as typed; a project's page, its version,
// licence and packages and the texts that go with them; a text's page,
// the text as a document the arrow keys scroll, a long one in parts. A
// project whose licence does not let its texts go with the phone (a
// vendor's firmware) shows its licence's name alone; one that built files
// the phone boots from beside its root file system (the kernel, device
// trees, the bootloader) names them.

const (
	licensesPage = "licenses"
	// + a package of the project.
	licensePage = "lic:"
	// + the package, the text's place in the project's and the part.
	licenseTextPage = "lictext:"
	// A part's Markdown at most: the system lays a document out again for
	// every frame (about 0.5 ms a KB).
	licensePart = 24 << 10
	// The packages a project's page names; the rest are counted.
	licensePackagesShown = 12
)

// licenses: the list, once answered (err: why not); find: what is typed
// in its search field; texts: the texts of the project of textsOf, the
// one whose pages are open.
type licenses struct {
	list    *ui.Licenses
	err     string
	asked   bool
	find    string
	textsOf string
	texts   *ui.Licenses
	textErr string
}

func (p *app) licensesScreen() ui.Screen {
	l := &p.lic
	s := ui.Screen{ID: licensesPage, Title: tr.T("Open-source licences")}
	switch {
	case l.err != "":
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, l.err)}
		return s
	case l.list == nil:
		s.Busy = true
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Loading…"))}
		return s
	}
	find := strings.ToLower(strings.TrimSpace(l.find))
	packages := 0
	var rows []ui.Node
	for _, e := range l.list.Entries {
		pkgs := licensePackages(e)
		packages += len(pkgs)
		if find != "" && !licenseMatches(e, find) {
			continue
		}
		n := ui.Node{Kind: ui.KindItem, ID: licensePage + e.Packages[0], Title: e.Name, Subtitle: licenseLine(e),
			Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
		if len(pkgs) > 1 {
			n.Trailing = tr.T("%d packages", len(pkgs))
		}
		rows = append(rows, n)
	}
	heading := tr.T("All (%d)", len(rows))
	if find != "" {
		heading = tr.T("Found (%d)", len(rows))
	}
	s.Focus = "find"
	// The names are ASCII: the field starts in English, as an address's does.
	field := ui.Node{Kind: ui.KindInput, ID: "find", Placeholder: tr.T("Find a project, package or licence"), Keyboard: ui.KeyboardURL, Live: true}
	s.Body = append([]ui.Node{field, sdk.Section(heading)}, rows...)
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The software of this phone comes from these %d open-source projects (%d packages), under their licences. A licence that does not let its texts go with the phone (a vendor's firmware's) shows its name alone.",
		len(l.list.Entries), packages)))
	return s
}

func licenseMatches(e ui.LicenseEntry, find string) bool {
	if strings.Contains(strings.ToLower(e.Name), find) || strings.Contains(strings.ToLower(e.License), find) {
		return true
	}
	for _, pkg := range slices.Concat(e.Packages, e.Deployed) {
		if strings.Contains(strings.ToLower(pkg), find) {
			return true
		}
	}
	return false
}

// licensePackages: the entry's packages; none where Packages are only its
// deployed files' names (the Shell gives them to a Settings of before
// Deployed).
func licensePackages(e ui.LicenseEntry) []string {
	if len(e.Deployed) > 0 && slices.Equal(e.Packages, e.Deployed) {
		return nil
	}
	return e.Packages
}

func licenseLine(e ui.LicenseEntry) string {
	if e.Version == "" {
		return e.License
	}
	return e.Version + " · " + e.License
}

// licenseEntry is pkg's project in the list.
func (p *app) licenseEntry(pkg string) (ui.LicenseEntry, bool) {
	if p.lic.list != nil {
		for _, e := range p.lic.list.Entries {
			for _, name := range e.Packages {
				if name == pkg {
					return e, true
				}
			}
		}
	}
	return ui.LicenseEntry{}, false
}

func (p *app) licenseScreen(pkg string) ui.Screen {
	s := ui.Screen{ID: licensePage + pkg, Title: tr.T("Open-source licences")}
	e, ok := p.licenseEntry(pkg)
	switch {
	case p.lic.err != "":
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, p.lic.err)}
		return s
	case p.lic.list == nil:
		s.Busy = true
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Loading…"))}
		return s
	case !ok:
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Nothing found"))}
		return s
	}
	s.Title = e.Name
	if e.Version != "" {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Text: tr.T("Version: %s", e.Version)})
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Text: tr.T("Licence: %s", e.License)})
	if pkgs := licensePackages(e); len(pkgs) > 0 {
		names := strings.Join(pkgs[:min(len(pkgs), licensePackagesShown)], ", ")
		if more := len(pkgs) - licensePackagesShown; more > 0 {
			names = tr.T("%s and %d more", names, more)
		}
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Packages: %s", names)))
	}
	if len(e.Deployed) > 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Not in the root file system: %s", strings.Join(e.Deployed, ", "))))
	}
	if e.Withheld {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Its licence does not let its texts go with the phone: only the licence's name is shown.")))
		return s
	}
	if len(e.Files) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No text of its licence came with the system.")))
		return s
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Texts")))
	for i, f := range e.Files {
		// A text is named by its path in the source, whose end tells the
		// texts of a project apart (src/github.com/kario-os/kario/ime/data/
		// NOTICE.CLDR): read whole, not cut on a narrow screen.
		n := ui.Node{Kind: ui.KindItem, ID: fmt.Sprintf("%s%s:%d:0", licenseTextPage, pkg, i), Title: f.Name,
			Trailing: bytesLabel(uint64(f.Size)), Actions: []ui.Action{sdk.Open(tr.T("Open"))}, Wrap: true}
		if f.Notice {
			n.Subtitle = tr.T("NOTICE file: goes with the software wherever it goes")
		}
		s.Body = append(s.Body, n)
	}
	return s
}

// licenseTextID splits a text page's ID: the package, the text's place
// and the part.
func licenseTextID(id string) (string, int, int, bool) {
	rest, ok := strings.CutPrefix(id, licenseTextPage)
	i := strings.LastIndexByte(rest, ':')
	if !ok || i < 0 {
		return "", 0, 0, false
	}
	j := strings.LastIndexByte(rest[:i], ':')
	if j < 0 {
		return "", 0, 0, false
	}
	n, err1 := strconv.Atoi(rest[j+1 : i])
	part, err2 := strconv.Atoi(rest[i+1:])
	return rest[:j], n, part, err1 == nil && err2 == nil && n >= 0 && part >= 0
}

func (p *app) licenseTextScreen(pkg string, n, part int) ui.Screen {
	s := ui.Screen{ID: fmt.Sprintf("%s%s:%d:%d", licenseTextPage, pkg, n, part), Title: tr.T("Open-source licences")}
	if e, ok := p.licenseEntry(pkg); ok && n < len(e.Files) {
		s.Title = e.Files[n].Name
	}
	l := &p.lic
	switch {
	case l.textsOf == pkg && l.textErr != "":
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, l.textErr)}
		return s
	case l.textsOf != pkg || l.texts == nil:
		s.Busy = true
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Loading…"))}
		return s
	case n >= len(l.texts.Texts):
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Nothing found"))}
		return s
	}
	parts := licenseMarkdown(l.texts.Texts[n])
	part = min(part, len(parts)-1)
	s.Body = []ui.Node{{Kind: ui.KindDoc, Text: parts[part]}}
	if len(parts) > 1 {
		s.Title = tr.T("%s (%d of %d)", s.Title, part+1, len(parts))
	}
	if part+1 < len(parts) {
		s.Actions = append(s.Actions, ui.Action{ID: "next", Label: tr.T("Next part"), Key: "n"})
		s.Center = "next"
	}
	if part > 0 {
		s.Actions = append(s.Actions, ui.Action{ID: "prev", Label: tr.T("Previous part"), Key: "p"})
	}
	return s
}

// A line that starts an item of a list: 1. (a) iv) - * •.
var licenseItem = regexp.MustCompile(`^(\(?([0-9]{1,3}|[a-zA-Z]|[ivxIVX]{1,5})[.)]|[-*•])\s`)

// markdownPunct escapes every ASCII punctuation mark (CommonMark's
// backslash escapes).
var markdownPunct = strings.NewReplacer(func() []string {
	var r []string
	for _, c := range "\\!\"#$%&'()*+,-./:;<=>?@[]^_`{|}~" {
		r = append(r, string(c), `\`+string(c))
	}
	return r
}()...)

// licenseMarkdown is a plain text as Markdown in parts of licensePart at
// most, split between paragraphs: every ASCII punctuation mark escaped
// and the indent dropped, so nothing reads as Markdown; within a
// paragraph the lines join (they wrap on the screen) but after a short
// one (a heading, an address) or before an item of a list, and every line
// of a paragraph of short lines keeps its own.
func licenseMarkdown(text string) []string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\f", "\n", "\t", "    ").Replace(text)
	var paras [][]string
	var cur []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			if len(cur) > 0 {
				paras, cur = append(paras, cur), nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		paras = append(paras, cur)
	}
	var parts []string
	var b strings.Builder
	for _, lines := range paras {
		width := 0
		for _, l := range lines {
			width = max(width, utf8.RuneCountInString(l))
		}
		var md strings.Builder
		for i, l := range lines {
			md.WriteString(markdownPunct.Replace(l))
			switch {
			case i == len(lines)-1:
			case width < 50 || utf8.RuneCountInString(l) < width*3/5 || licenseItem.MatchString(lines[i+1]):
				md.WriteString("\\\n")
			default:
				md.WriteString("\n")
			}
		}
		if b.Len() > 0 && b.Len()+2+md.Len() > licensePart {
			parts = append(parts, b.String())
			b.Reset()
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(md.String())
	}
	return append(parts, b.String())
}

// loadLicenses asks for the list where it is not there, not after a
// refusal (opening the page again clears it).
func (p *app) loadLicenses() {
	l := &p.lic
	if l.list != nil || l.asked || l.err != "" {
		return
	}
	l.asked = true
	var got ui.Licenses
	p.a.Go(ui.CapSystemLicenses, nil, &got, func(err error) {
		l.asked = false
		if err != nil {
			l.err = sdk.Reason(err)
		} else {
			l.list = &got
		}
		p.refreshLicenses()
	})
}

// loadLicenseTexts asks for the texts of pkg's project, in place of the
// last project's; after a refusal, only again.
func (p *app) loadLicenseTexts(pkg string, again bool) {
	l := &p.lic
	if l.textsOf == pkg && (l.textErr == "" || !again) {
		return
	}
	l.textsOf, l.texts, l.textErr = pkg, nil, ""
	var got ui.Licenses
	p.a.Go(ui.CapSystemLicenses, ui.LicensesArgs{Package: pkg}, &got, func(err error) {
		if l.textsOf != pkg {
			return
		}
		if err != nil {
			l.textErr = sdk.Reason(err)
		} else {
			l.texts = &got
		}
		p.refreshLicenses()
	})
}

// refreshLicenses shows the answers on the licence pages open.
func (p *app) refreshLicenses() {
	for _, id := range p.pages {
		if s, ok := p.licensesScreenByID(id); ok {
			p.a.Update(s)
		}
	}
}

// licensesScreenByID builds these pages by their IDs, asking for what
// they show where it is not there (a page restored after a restart).
func (p *app) licensesScreenByID(id string) (ui.Screen, bool) {
	if id == licensesPage {
		p.loadLicenses()
		return p.licensesScreen(), true
	}
	if pkg, ok := strings.CutPrefix(id, licensePage); ok {
		p.loadLicenses()
		return p.licenseScreen(pkg), true
	}
	if pkg, n, part, ok := licenseTextID(id); ok {
		p.loadLicenses()
		p.loadLicenseTexts(pkg, false)
		return p.licenseTextScreen(pkg, n, part), true
	}
	return ui.Screen{}, false
}

// licensesAction handles these pages' presses; false for the rest. A page
// goes up before its request: the Shell answers at once, and a page
// pushed after the answer is a late page (shell/late.go).
func (p *app) licensesAction(e sdk.ActionEvent) bool {
	switch {
	case e.Screen == "about" && e.Action == licensesPage:
		p.lic.find, p.lic.err = "", ""
		p.push(p.licensesScreen())
		p.loadLicenses()
	case e.Screen == licensesPage && e.Node == "find" && e.Action == "changed":
		p.lic.find = e.Value
		p.a.Update(p.licensesScreen())
	case e.Screen == licensesPage && strings.HasPrefix(e.Node, licensePage):
		pkg := strings.TrimPrefix(e.Node, licensePage)
		p.push(p.licenseScreen(pkg))
		if entry, ok := p.licenseEntry(pkg); ok && !entry.Withheld && len(entry.Files) > 0 {
			p.loadLicenseTexts(pkg, true)
		}
	case strings.HasPrefix(e.Screen, licensePage) && strings.HasPrefix(e.Node, licenseTextPage):
		if pkg, n, part, ok := licenseTextID(e.Node); ok {
			p.loadLicenseTexts(pkg, true)
			p.push(p.licenseTextScreen(pkg, n, part))
		}
	case strings.HasPrefix(e.Screen, licenseTextPage) && (e.Action == "next" || e.Action == "prev"):
		pkg, n, part, ok := licenseTextID(e.Screen)
		if !ok {
			return true
		}
		if e.Action == "next" {
			part++
		} else {
			part = max(part-1, 0)
		}
		s := p.licenseTextScreen(pkg, n, part)
		if k := len(p.pages); k > 0 && p.pages[k-1] == e.Screen {
			p.pages[k-1] = s.ID
		}
		p.a.Replace(s)
	default:
		return false
	}
	return true
}
