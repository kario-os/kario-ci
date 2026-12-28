package shell

import (
	"archive/zip"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/ui"
)

// The open-source licences of the software the system carries
// (24-sku-framework.md §8.5): share/phone/licenses.zip beside the apps,
// which phone-licenses.bbclass writes into the image and make build into
// the dev build's prefix: index.json, a line per package of the image and
// its initramfs, and the texts it names, each once. system.licenses reads
// it off the main loop at each call (Settings calls once a page); the
// packages of one recipe with the same version, licence and texts make
// one entry, the kernel's thousand modules one. A line of the files a
// recipe deployed beside the root file system (the kernel's Image, device
// trees, the bootloader) joins its recipe's entry as Deployed, and gives
// an entry without packages their names as Packages, which a Settings of
// before Deployed shows and asks for.

const (
	licensesFile = "licenses.zip"
	// An answer's texts at most, under the wire's line with JSON's
	// escapes: an entry's are a few KB, the largest (a vendor's, the
	// kernel's) under a MB.
	maxLicenseTexts = 2 << 20
)

var errNoLicenses, errNoPackage = errors.New("no licences"), errors.New("no such package")

type licensePackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Recipe  string `json:"recipe"`
	License string `json:"license"`
	Files   []struct {
		Name   string `json:"name"`
		Text   string `json:"text"`
		Notice bool   `json:"notice"`
	} `json:"files"`
	Withheld bool     `json:"withheld"`
	Deployed []string `json:"deployed"`
}

func (c *Core) licenses(args ui.LicensesArgs, reply func(any, error)) {
	path := filepath.Join(filepath.Dir(c.cfg.AppsDir), licensesFile)
	go func() {
		v, err := readLicenses(path, args.Package)
		c.ev <- func() {
			switch {
			case errors.Is(err, errNoLicenses):
				err = errors.New(tr.T("This system carries no list of its open-source licences"))
			case errors.Is(err, errNoPackage):
				err = errors.New(tr.T("No such package"))
			}
			reply(v, err)
		}
	}()
}

// readLicenses: the entries of the index at path, or pkg's entry and its
// texts.
func readLicenses(path, pkg string) (ui.Licenses, error) {
	z, err := zip.OpenReader(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ui.Licenses{}, errNoLicenses
	}
	if err != nil {
		return ui.Licenses{}, err
	}
	defer z.Close()
	var index struct {
		Packages []licensePackage `json:"packages"`
	}
	raw, err := zipRead(&z.Reader, "index.json", maxLicenseTexts)
	if err == nil {
		err = json.Unmarshal(raw, &index)
	}
	if err != nil {
		return ui.Licenses{}, fmt.Errorf("%s: %w", path, err)
	}
	entries, texts := licenseEntries(&z.Reader, index.Packages)
	if pkg == "" {
		return ui.Licenses{Entries: entries}, nil
	}
	i := slices.IndexFunc(entries, func(e ui.LicenseEntry) bool { return slices.Contains(e.Packages, pkg) })
	if i < 0 {
		return ui.Licenses{}, errNoPackage
	}
	out := ui.Licenses{Entries: entries[i : i+1]}
	left := maxLicenseTexts
	for _, name := range texts[i] {
		b, err := zipRead(&z.Reader, name, left)
		if err != nil {
			return ui.Licenses{}, fmt.Errorf("%s: %w", path, err)
		}
		left -= len(b)
		out.Texts = append(out.Texts, string(b))
	}
	return out, nil
}

// licenseEntries groups the index's packages, and gives each entry's
// texts by their names in the zip.
func licenseEntries(z *zip.Reader, pkgs []licensePackage) ([]ui.LicenseEntry, [][]string) {
	sizes := map[string]int{}
	for _, f := range z.File {
		sizes[f.Name] = int(f.UncompressedSize64)
	}
	var entries []ui.LicenseEntry
	var texts [][]string
	at := map[string]int{}
	for _, p := range pkgs {
		var key strings.Builder
		fmt.Fprintf(&key, "%s\x00%s\x00%s\x00%t", cmp.Or(p.Recipe, p.Name), p.Version, p.License, p.Withheld)
		for _, f := range p.Files {
			fmt.Fprintf(&key, "\x00%s\x00%s\x00%t", f.Name, f.Text, f.Notice)
		}
		i, ok := at[key.String()]
		if !ok {
			i = len(entries)
			at[key.String()] = i
			e := ui.LicenseEntry{Name: cmp.Or(p.Recipe, p.Name), Version: p.Version, License: p.License, Withheld: p.Withheld}
			var names []string
			for _, f := range p.Files {
				e.Files = append(e.Files, ui.LicenseFile{Name: f.Name, Size: sizes[f.Text], Notice: f.Notice})
				names = append(names, f.Text)
			}
			entries, texts = append(entries, e), append(texts, names)
		}
		if len(p.Deployed) > 0 {
			entries[i].Deployed = append(entries[i].Deployed, p.Deployed...)
		} else {
			entries[i].Packages = append(entries[i].Packages, p.Name)
		}
	}
	for i := range entries {
		e := &entries[i]
		slices.Sort(e.Deployed)
		e.Deployed = slices.Compact(e.Deployed)
		if len(e.Packages) == 0 {
			e.Packages = slices.Clone(e.Deployed)
		}
	}
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		ea, eb := entries[a], entries[b]
		return cmp.Or(cmp.Compare(strings.ToLower(ea.Name), strings.ToLower(eb.Name)), cmp.Compare(ea.Version, eb.Version))
	})
	sorted, sortedTexts := make([]ui.LicenseEntry, len(order)), make([][]string, len(order))
	for i, j := range order {
		sorted[i], sortedTexts[i] = entries[j], texts[j]
		slices.Sort(sorted[i].Packages)
	}
	return sorted, sortedTexts
}

// zipRead reads the zip's file name, of at most limit bytes.
func zipRead(z *zip.Reader, name string, limit int) ([]byte, error) {
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err == nil && len(b) > limit {
		err = fmt.Errorf("%s: more than %d bytes", name, limit)
	}
	return b, err
}
