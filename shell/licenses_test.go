package shell

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// writeLicenses writes share/phone/licenses.zip as phone-licenses.py does:
// index.json and the texts it names.
func writeLicenses(t *testing.T, path string, pkgs []map[string]any, texts map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	index, _ := json.Marshal(map[string]any{"packages": pkgs})
	files := map[string]string{"index.json": string(index)}
	for k, v := range texts {
		files[k] = v
	}
	for name, body := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func licensePkg(name, recipe, version, licence string, withheld bool, files ...[3]any) map[string]any {
	var fs []map[string]any
	for _, f := range files {
		fs = append(fs, map[string]any{"name": f[0], "text": f[1], "notice": f[2]})
	}
	return map[string]any{"name": name, "recipe": recipe, "version": version, "license": licence, "withheld": withheld, "files": fs}
}

// system.licenses, off the main loop: the list groups the packages of a
// recipe with the same version, licence and texts (the kernel's modules)
// in the order of the names, whatever their case; a package gives its
// entry with the texts in its files' order, a withheld one its licence's
// name alone. A package not in the list, a system without the file, and
// texts over the limit are refused; system apps only.
func TestSystemLicenses(t *testing.T) {
	c := loopCore(t, t.TempDir())
	path := filepath.Join(filepath.Dir(c.cfg.AppsDir), licensesFile)
	a := capWalkApp()
	call := func(args string) (ui.Licenses, error) {
		t.Helper()
		type answer struct {
			v   any
			err error
		}
		got := make(chan answer, 1)
		_ = c.onLoop(func() error {
			c.broker.dispatch(a, ui.Msg{T: ui.MsgReq, Cap: ui.CapSystemLicenses, Args: json.RawMessage(args)},
				func(v any, err error) { got <- answer{v, err} })
			return nil
		})
		select {
		case r := <-got:
			l, _ := r.v.(ui.Licenses)
			return l, r.err
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
		}
		return ui.Licenses{}, nil
	}

	if _, err := call(`{}`); err == nil || err.Error() != tr.T("This system carries no list of its open-source licences") {
		t.Fatalf("no file: %v", err)
	}
	apache, notice, gpl := "texts/a", "texts/n", "texts/g"
	writeLicenses(t, path, []map[string]any{
		licensePkg("libttspico0", "picotts", "1.0", "Apache-2.0", false, [3]any{"Apache-2.0", apache, false}, [3]any{"lib/NOTICE", notice, true}),
		licensePkg("kernel-module-b", "linux-yocto", "6.18", "GPL-2.0-only", false, [3]any{"GPL-2.0-only", gpl, false}),
		licensePkg("kernel-module-a", "linux-yocto", "6.18", "GPL-2.0-only", false, [3]any{"GPL-2.0-only", gpl, false}),
		licensePkg("libttspico-voice-en-us", "picotts", "1.0", "Apache-2.0", false, [3]any{"Apache-2.0", apache, false}, [3]any{"lib/NOTICE", notice, true}),
		licensePkg("firmware-qcom-adsp", "firmware-qcom", "2", "Proprietary", true),
		licensePkg("busybox", "busybox", "1.37.0", "GPL-2.0-only & bzip2-1.0.6", false, [3]any{"GPL-2.0-only", gpl, false}),
		licensePkg("Zlib", "Zlib", "1.3", "Zlib", false),
	}, map[string]string{apache: "Apache License\nVersion 2.0, January 2004\n", notice: "Copyright (C) 2008-2009 SVOX AG\n", gpl: "GNU GENERAL PUBLIC LICENSE\n"})

	l, err := call(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range l.Entries {
		names = append(names, e.Name+":"+strings.Join(e.Packages, ","))
	}
	if want := "busybox:busybox firmware-qcom:firmware-qcom-adsp linux-yocto:kernel-module-a,kernel-module-b " +
		"picotts:libttspico-voice-en-us,libttspico0 Zlib:Zlib"; strings.Join(names, " ") != want {
		t.Fatalf("entries %q, want %q", strings.Join(names, " "), want)
	}
	if l.Texts != nil {
		t.Fatalf("the list carries texts: %q", l.Texts)
	}
	pico := l.Entries[3]
	if pico.Version != "1.0" || pico.License != "Apache-2.0" || len(pico.Files) != 2 || pico.Files[1] != (ui.LicenseFile{Name: "lib/NOTICE", Size: 32, Notice: true}) {
		t.Fatalf("picotts: %+v", pico)
	}
	if fw := l.Entries[1]; !fw.Withheld || fw.License != "Proprietary" || fw.Files != nil {
		t.Fatalf("firmware: %+v", fw)
	}

	l, err = call(`{"package": "libttspico-voice-en-us"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 1 || l.Entries[0].Name != "picotts" || len(l.Texts) != 2 ||
		!strings.HasPrefix(l.Texts[0], "Apache License") || l.Texts[1] != "Copyright (C) 2008-2009 SVOX AG\n" {
		t.Fatalf("picotts' texts: %+v", l)
	}
	if l, err = call(`{"package": "firmware-qcom-adsp"}`); err != nil || len(l.Entries) != 1 || len(l.Texts) != 0 {
		t.Fatalf("the firmware's: %+v %v", l, err)
	}
	if _, err := call(`{"package": "nope"}`); err == nil || err.Error() != tr.T("No such package") {
		t.Fatalf("an unknown package: %v", err)
	}

	writeLicenses(t, path, []map[string]any{licensePkg("big", "big", "1", "MIT", false, [3]any{"MIT", "texts/big", false})},
		map[string]string{"texts/big": strings.Repeat("x", maxLicenseTexts+1)})
	if _, err := call(`{"package": "big"}`); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("texts over the limit: %v", err)
	}

	if need := capPerms[ui.CapSystemLicenses]; len(need) != 1 || need[0] != ui.PermSystem {
		t.Fatalf("system.licenses needs %q", need)
	}
}

// A recipe's deployed files join the entry of its packages of the same
// version, licence and texts (the kernel's Image beside its modules); a
// recipe without packages (the bootloader) makes an entry of its own,
// whose Packages are those files, as a Settings of before Deployed lists
// and asks for them.
func TestLicensesDeployed(t *testing.T) {
	path := filepath.Join(t.TempDir(), licensesFile)
	gpl, bsd := "texts/g", "texts/b"
	deployed := func(p map[string]any, files ...string) map[string]any {
		p["deployed"] = files
		return p
	}
	writeLicenses(t, path, []map[string]any{
		licensePkg("kernel-module-a", "linux-yocto", "6.18", "GPL-2.0-only", false, [3]any{"GPL-2.0-only", gpl, false}),
		deployed(licensePkg("linux-yocto (deployed)", "linux-yocto", "6.18", "GPL-2.0-only", false,
			[3]any{"GPL-2.0-only", gpl, false}), "dtb/qcm6490-ref.dtb", "Image"),
		deployed(licensePkg("abl-kario (deployed)", "abl-kario", "1.0", "BSD-2-Clause-Patent", false,
			[3]any{"BSD-2-Clause-Patent", bsd, false}), "abl.elf"),
	}, map[string]string{gpl: "GNU GENERAL PUBLIC LICENSE\n", bsd: "BSD-2-Clause-Patent\n"})

	l, err := readLicenses(path, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range l.Entries {
		got = append(got, e.Name+":"+strings.Join(e.Packages, ",")+":"+strings.Join(e.Deployed, ","))
	}
	if want := "abl-kario:abl.elf:abl.elf linux-yocto:kernel-module-a:Image,dtb/qcm6490-ref.dtb"; strings.Join(got, " ") != want {
		t.Fatalf("entries %q, want %q", strings.Join(got, " "), want)
	}
	l, err = readLicenses(path, "abl.elf")
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "abl-kario" || len(l.Texts) != 1 || l.Texts[0] != "BSD-2-Clause-Patent\n" {
		t.Fatalf("the bootloader's entry: %+v %v", l, err)
	}
	if _, err := readLicenses(path, "linux-yocto (deployed)"); err != errNoPackage {
		t.Fatalf("the line's own name: %v", err)
	}
	raw, _ := json.Marshal(ui.LicenseEntry{Name: "busybox", Packages: []string{"busybox"}})
	if strings.Contains(string(raw), "deployed") {
		t.Fatalf("an entry without deployed files: %s", raw)
	}
}
