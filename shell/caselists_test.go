package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// A case that fails leaves none of what it added to the runs after it on
// the same state directory, as the emulator's servicepaths, update, full
// data and data move tests run several headless runs on /var/lib/phone,
// each stopping at its first failure. The first Shell's run leaves a file for
// the next, as cryptmove-test's fill does; the second's case installs an
// app, takes a contact in from a paired device (its card into Files with
// it) and fails; the third Shell has neither the app, the contact nor the
// card, and still has what was there before: an app installed before, the
// demo contacts, the file left on purpose. Before, the app, the contact
// and the card were all there.
func TestFailedCaseLeavesNoAppOrContactToTheNextRun(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	installStoreApp(t, p.state, "test.kept")
	leftoverExample(t, p.root)
	c, stop := p.core()
	var out strings.Builder
	if r := (&Runner{C: c, Out: &out}); !r.Run("== leaves a file for the next run\nfile-put kept.txt kept\n") {
		t.Fatalf("the first run failed:\n%s", out.String())
	}
	people := contactNames(c)
	stop()

	c, stop = p.core()
	c.bt = &simBT{enabled: true, confirm: c.confirmPairing, serve: c.obexServe, peerBox: &c.radios.obex}
	out.Reset()
	r := &Runner{C: c, Out: &out}
	if r.Run("== adds an app and a contact and fails\nsetting developer_mode 1\npkg-install leftover\nbt-pair Kario headset\n" +
		`bt-push card.vcf BEGIN:VCARD\nVERSION:3.0\nFN:Left Behind\nTEL:13700004444\nEND:VCARD` +
		"\nwait card.vcf 8000\nkey enter\nbt-peer-result ok\nwait Left Behind 5000\nkey enter\ncarddav-contact Left Behind | 4444 5000\n" +
		"wait not-on-the-screen 50\n") {
		t.Fatalf("passed:\n%s", out.String())
	}
	if got := caseLine(r.Cases); got != "adds an app and a contact and fails FAIL" || !strings.Contains(r.Cases[0].Message, "not-on-the-screen") {
		t.Fatalf("%s (%s): it failed before its last step\n%s", got, r.Cases[0].Message, out.String())
	}
	hasAll(t, out.String(), "  apps com.example.leftover; contacts Left Behind; files in Files card.vcf taken away, the run found none of them (the case did not run to its end): <nil>\n")
	stop()

	c, _ = p.core()
	if a := c.appByID("com.example.leftover"); a != nil {
		t.Errorf("the next Shell has the app the failed case installed (installed %v)", a.M.installed)
	}
	if a := c.appByID("test.kept"); a == nil || !a.M.installed {
		t.Error("the app installed before the runs is gone")
	}
	if got := contactNames(c); !slices.Equal(got, people) {
		t.Errorf("the next Shell's contacts:\n%q\nwant those before the failed case:\n%q", got, people)
	}
	if got := fileNames(c); !slices.Equal(got, []string{"kept.txt"}) {
		t.Errorf("the next Shell's Files: %q, want only the file the first run left", got)
	}
}

// Where the cases that would take it away do not run, the part's end
// takes away what the part added: those an --only run leaves out, and
// after a part that leaves it (which fails its last case). So the next
// part finds none of it. What a case leaves for the next case of its part
// still reaches it.
func TestPartEndTakesAwayWhatThePartAdded(t *testing.T) {
	if !alone(t) {
		return
	}
	const (
		adds  = "== adds\nfile-put left.txt left\nphoto-put left 8x8\n"
		drops = "== drops it\nfiles left.txt present 100\nfiles-drop left.txt\nphoto-drop left\n"
		b1    = "#part b\n== b1\nfiles left.txt absent 100\n"
		gone  = "  files in Files left.txt; photos and videos left taken away, the run found none of them (#part a ends): <nil>\n"
	)
	for _, s := range []struct {
		name, script, only, cases string
		gone                      bool
	}{
		{"carried to the part's next case", "sleep 10\n#part a\n" + adds + drops + b1, "", "adds PASS, drops it PASS, b1 PASS", false},
		{"the case that takes it away left out", "sleep 10\n#part a\n" + adds + drops + b1, "adds|b1", "adds PASS, drops it SKIP, b1 PASS", true},
		{"left by the part", "sleep 10\n#part a\n" + adds + b1, "", "adds FAIL, b1 PASS", true},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := snapCore(t)
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			if s.only != "" {
				r.Only = regexp.MustCompile(s.only)
			}
			r.Run(s.script)
			if got := caseLine(r.Cases); got != s.cases {
				t.Fatalf("cases %s, want %s\n%s", got, s.cases, out.String())
			}
			if strings.Contains(out.String(), gone) != s.gone {
				t.Errorf("taken away at the part's end %v, want %v:\n%s", !s.gone, s.gone, out.String())
			}
			if len(c.files.Items) > 0 || slices.ContainsFunc(c.media.items, func(it *mediaItem) bool { return it.Name == "left" }) {
				t.Errorf("Files %q and %d photos at the end", fileNames(c), len(c.media.items))
			}
		})
	}
}

// What the run found stays: a contact renamed since, one added with the
// name of one it found, one of an account's address book (the server's,
// which the sync would delete there). So does all a script without parts
// leaves at its end, which the emulator's next run may go on from. What
// listsBack takes away, it takes away as the Shell does: a VPN profile, a
// pairing, a Wi-Fi network, a web page's permission go with what was kept
// of them.
func TestListsBackKeepsWhatTheRunFound(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	sim := &simBT{enabled: true}
	c.bt = sim
	sim.addPeer("Car kit", false)
	book := c.contactBook()
	demo := c.contacts()[0].Name
	before, err := book.Save(ui.Contact{Name: "Before", Number: "13700001111", Book: ui.BookPhone})
	if err != nil {
		t.Fatal(err)
	}
	const key = "com.phone.browser/http:127.0.0.1:9"
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if !r.Run("== adds\nwifi-join Kario-Office kario1234\nperm-set " + key + " location granted\nfile-put left.txt left\n") {
		t.Fatalf("the run failed:\n%s", out.String())
	}
	if strings.Contains(out.String(), "taken away") {
		t.Errorf("a script without parts took away what its case left at its end:\n%s", out.String())
	}
	for _, x := range []ui.Contact{
		{ID: before.ID, Name: "After", Number: "13700001111"},
		{Name: demo, Number: "13700002222", Book: ui.BookPhone},
		{Name: "Server card", Number: "13700003333", Book: "acct/b1"},
		{Name: "Gone", Number: "13700004444", Book: ui.BookPhone},
	} {
		if _, err := book.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	c.vpn.st.Profiles = append(c.vpn.st.Profiles, &vpnProfile{ID: "v1", Name: "Left tunnel"})
	if err := sim.pair("02:4B:41:52:49:01"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	r.listsBack("a test")
	hasAll(t, out.String(), "  contacts Gone; files in Files left.txt; VPN profiles Left tunnel; known Wi-Fi networks Kario-Office; "+
		"Bluetooth pairings Car kit (02:4B:41:52:49:01); web pages' permissions "+key+" location granted taken away, the run found none of them (a test): <nil>\n")
	names := contactNames(c)
	for _, n := range []string{"After", "Server card"} {
		if !slices.Contains(names, n) {
			t.Errorf("%s is gone: %q", n, names)
		}
	}
	if slices.Contains(names, "Gone") || slices.Contains(names, "Before") {
		t.Errorf("contacts: %q", names)
	}
	if n := len(slices.DeleteFunc(names, func(n string) bool { return n != demo })); n != 2 {
		t.Errorf("%d contacts named %s, want the one found and the one added", n, demo)
	}
	_, known, _, _ := wifiLook(c.wifi)
	_, paired, _, _ := btLook(sim)
	if c.vpn.profile("v1") != nil || slices.Contains(known, "Kario-Office") || len(paired) > 0 || len(webGrants(c)) > 0 || len(c.files.Items) > 0 {
		t.Errorf("left: VPN profiles %d, known networks %q, pairings %q, web pages' permissions %q, Files %q",
			len(c.vpn.st.Profiles), known, paired, webGrants(c), fileNames(c))
	}
}

// With --keep-going the state copy goes back after a failed case, and the
// runner takes nothing away itself.
func TestKeepGoingLeavesTheTakingAwayToTheStateCopy(t *testing.T) {
	if !alone(t) {
		return
	}
	p := newKeepPhone(t)
	r, out := p.keepGoing(func() string {
		return "== adds a file and fails\nfile-put during.txt y\nwait not-on-the-screen 50\n== finds none\nfiles during absent 100\n"
	})
	if got := caseLine(r.Cases); got != "adds a file and fails FAIL, finds none PASS" {
		t.Fatalf("cases %s\n%s", got, out)
	}
	if strings.Contains(out, "taken away") {
		t.Errorf("taken away with --keep-going:\n%s", out)
	}
}

// leftoverExample is the sample app pkg-install leftover installs.
func leftoverExample(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "examples", "leftover")
	_ = os.MkdirAll(dir, 0o755)
	for name, f := range map[string]struct {
		text string
		mode os.FileMode
	}{
		"manifest.json": {`{"id": "com.example.leftover", "name": "Leftover", "exec": "app", "version": "1.0"}`, 0o644},
		"app":           {"#!/bin/sh\nexec cat <&3 >/dev/null\n", 0o755},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(f.text), f.mode); err != nil {
			t.Fatal(err)
		}
	}
}

func contactNames(c *Core) []string {
	var out []string
	for _, x := range c.contacts() {
		out = append(out, x.Name)
	}
	slices.Sort(out)
	return out
}

func fileNames(c *Core) []string {
	var out []string
	for _, f := range c.files.Items {
		out = append(out, f.Name)
	}
	slices.Sort(out)
	return out
}
