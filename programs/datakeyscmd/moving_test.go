package datakeyscmd

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
)

// fakeSystemctl has phone-datakeys see p's run directory as the phone's and
// systemctl record each call with what the file of the move said then.
func (p *phone) fakeSystemctl() (calls *[]string, seen *[]datacrypt.Progress) {
	calls, seen = &[]string{}, &[]datacrypt.Progress{}
	wasDir, wasCtl := phoneRunDir, systemctl
	phoneRunDir = p.runDir
	systemctl = func(args ...string) error {
		*calls = append(*calls, strings.Join(args, " "))
		g, err := datacrypt.ReadMoving(datacrypt.MovingFile(p.runDir))
		if err != nil {
			p.t.Errorf("systemctl %s: %v", strings.Join(args, " "), err)
		}
		*seen = append(*seen, g)
		return nil
	}
	p.t.Cleanup(func() { phoneRunDir, systemctl = wasDir, wasCtl })
	return calls, seen
}

// While it moves at the owner's request, phone-datakeys keeps how far it
// is where phone-datamoving.service reads it, starts that unit at the first
// directory without waiting for it and stops it before it ends, the file
// gone after; it says each directory as it starts moving it. A boot with
// nothing left to move starts nothing, nor does one not allowed to move.
func TestStartShowsTheMoveOnTheDisplay(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	calls, seen := p.fakeSystemctl()
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot=b1\n"), 0o600)
	code, out := p.do("start", "--persist-dir", persist)
	if code != 0 || !strings.Contains(out, "the owner's request is done") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if want := []string{"start --no-block " + movingUnit, "stop " + movingUnit}; !slices.Equal(*calls, want) {
		t.Errorf("systemctl %q, want %q", *calls, want)
	}
	if want := []datacrypt.Progress{{0, 4, "shell"}, {4, 4, ""}}; !slices.Equal(*seen, want) {
		t.Errorf("the file said %v, want %v", *seen, want)
	}
	if _, err := os.Stat(datacrypt.MovingFile(p.runDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file of the move left: %v", err)
	}
	for _, want := range []string{"phone-datakeys: moving shell into its class: 1 of 4\n", "phone-datakeys: moving apps into its class: 2 of 4\n",
		"phone-datakeys: moving media into its class: 3 of 4\n", "phone-datakeys: moving ../iwd into its class: 4 of 4\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	p.oldKept()

	p.kern.Boot()
	datacrypt.FakeBootID("b2")
	*calls = nil
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(*calls) > 0 || strings.Contains(out, "moving") {
		t.Errorf("the next boot: exit %d, systemctl %q\n%s", code, *calls, out)
	}

	p = newPhone(t)
	calls, _ = p.fakeSystemctl()
	persist = filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot=b0\n"), 0o600)
	if code, out := p.do("start", "--persist-dir", persist); code != 0 || len(*calls) > 0 || strings.Contains(out, "moving") {
		t.Errorf("not allowed: exit %d, systemctl %q\n%s", code, *calls, out)
	}
}

// The screen's unit reads the file phone-datakeys keeps in the phone's run
// directory and starts only while it is there, with the Shell's conditions
// on the display; started before sysinit.target as phone-datakeys runs, it
// waits for nothing of the boot's, phone-datakeys least of all, and
// nothing enables it. phone-fw-datakeys alone installs it.
func TestTheMovingScreensUnit(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	fw := "yocto/meta-phone/recipes-phone/phone-fw/"
	unit := read(fw + "files/" + movingUnit)
	file := datacrypt.MovingFile(phoneRunDir)
	for _, want := range []string{"\nExecStart=/usr/bin/phone-charger --data-moving " + file + " ", "\nConditionPathExists=" + file + "\n",
		"\nDefaultDependencies=no\n", "\nConflicts=shutdown.target\n", "\nRestart=on-failure\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("%s: no %q", movingUnit, want)
		}
	}
	for _, line := range strings.Split(read(fw+"files/phone-display.service"), "\n") {
		if strings.HasPrefix(line, "Condition") && !strings.Contains(unit, "\n"+line+"\n") {
			t.Errorf("%s lacks the Shell's %s", movingUnit, line)
		}
	}
	for _, re := range []string{`^(After|Requires|BindsTo|Wants)=.*\b(phone-datakeys|sysinit|local-fs|basic)\.`, `^\[Install\]`, `^Type=`} {
		if regexp.MustCompile(`(?m)` + re).MatchString(unit) {
			t.Errorf("%s has %s", movingUnit, re)
		}
	}
	recipe := read(fw + "phone-fw_0.1.bb")
	for _, want := range []string{"file://" + movingUnit, "install -m 0644 ${UNPACKDIR}/" + movingUnit + " ${D}${systemd_system_unitdir}/\n"} {
		if !strings.Contains(recipe, want) {
			t.Errorf("phone-fw: no %s", want)
		}
	}
	for _, m := range regexp.MustCompile(`(?m)^FILES:\$\{PN\}(-[\w-]+)? *[+.?:]?= *"([^"]*)"`).FindAllStringSubmatch(recipe, -1) {
		if has := strings.Contains(m[2], "${systemd_system_unitdir}/"+movingUnit); has != (m[1] == "-datakeys") {
			t.Errorf("FILES:${PN}%s has %s: %v", m[1], movingUnit, has)
		}
	}
}

// A run directory not the phone's (a selftest's phone-datakeys) starts no
// unit; the file of the move is kept there while it moves and removed.
func TestStartElsewhereStartsNoDisplay(t *testing.T) {
	p := newPhone(t)
	datacrypt.FakeBootID("b1")
	t.Cleanup(func() { datacrypt.FakeBootID("") })
	wasCtl := systemctl
	var calls []string
	systemctl = func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { systemctl = wasCtl })
	persist := filepath.Join(filepath.Dir(p.state), "slots")
	p.writeOld()
	if err := datacrypt.RequestMove(persist); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(persist, "datacrypt", "allowed"), []byte("boot=b1\n"), 0o600)
	code, out := p.do("start", "--persist-dir", persist)
	if code != 0 || len(calls) > 0 || !strings.Contains(out, "phone-datakeys: moving shell into its class: 1 of 4\n") {
		t.Errorf("exit %d, systemctl %q\n%s", code, calls, out)
	}
	if _, err := os.Stat(datacrypt.MovingFile(p.runDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file of the move left: %v", err)
	}
}
