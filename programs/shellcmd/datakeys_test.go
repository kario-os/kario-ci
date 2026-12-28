package shellcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/wipe"
)

// A stand-in phone-datakeys says which command it ran and whether the
// keys' directory was there then; held makes start hold a unit back, fail
// makes it fail.
const fakeDataKeys = `[ -d "$5/keystore/data-keys" ] && keys=keys || keys=none
echo "$1 $3 $keys" >> "$7/datakeys.log"
echo "phone-datakeys: $1"
[ -e "$7/fail" ] && exit 1
if [ "$1" = start ] && [ -e "$7/held" ]; then
	mkdir -p "$7/datakeys/held" && echo "keystore/ce: no ce key" > "$7/datakeys/held/phone-keystored.service"
fi
exit 0
`

func dataKeysPhone(t *testing.T) (bin, run, state, persist string) {
	t.Helper()
	bin, run, state = fakeServices(t, map[string]string{"phone-datakeys": fakeDataKeys})
	persist = filepath.Join(filepath.Dir(state), "persist")
	if err := os.MkdirAll(filepath.Join(state, "keystore/data-keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, run, state, persist
}

func dataKeysLog(run string) string {
	raw, _ := os.ReadFile(filepath.Join(run, "datakeys.log"))
	return string(raw)
}

// On a board whose data is encrypted, a restart in place takes the keys
// out of the kernel before the wipe a factory reset asked for (which
// destroys them), and phone-datakeys starts after it, as a phone's boot
// runs phone-wipe.service before phone-datakeys.service; a first boot has
// no keys to take out.
func TestBootStateRunsPhoneDatakeys(t *testing.T) {
	bin, run, state, persist := dataKeysPhone(t)
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	did, err := bootState(bin, "iv_ino_lblk_64", run, state, persist, true, &out)
	if err != nil || !did {
		t.Fatalf("wiped %v: %v\n%s", did, err, out.String())
	}
	if got := dataKeysLog(run); got != "stop iv_ino_lblk_64 keys\nstart iv_ino_lblk_64 none\n" {
		t.Errorf("phone-datakeys ran:\n%s", got)
	}
	if out.String() != "phone-datakeys: stop\nphone-datakeys: start\n" {
		t.Errorf("said:\n%s", out.String())
	}

	os.Remove(filepath.Join(run, "datakeys.log"))
	if did, err := bootState(bin, "iv_ino_lblk_64", run, state, persist, false, &out); err != nil || did {
		t.Errorf("a first boot: wiped %v: %v", did, err)
	}
	if got := dataKeysLog(run); got != "start iv_ino_lblk_64 none\n" {
		t.Errorf("a first boot: phone-datakeys ran:\n%s", got)
	}
}

// A factory reset on a board whose data is encrypted removes the list's
// directories phone-datakeys made beside the state directory (../iwd,
// ../bluetooth) before phone-datakeys starts again, as phone-wipe.service
// removes /var/lib/iwd and /var/lib/bluetooth: they would keep the
// destroyed keys' policies, and phone-datakeys would hold back their
// units. A boot without a wipe leaves them, and so does a wipe without
// encryption, where nothing made them.
func TestBootStateWipesTheListBesideTheState(t *testing.T) {
	for _, crypt := range []string{"iv_ino_lblk_64", ""} {
		bin, run, state := fakeServices(t, map[string]string{"phone-datakeys": `[ "$1" = start ] && ls -A "$5/.." > "$7/at-start"` + "\nexit 0\n"})
		persist := filepath.Join(filepath.Dir(state), "persist")
		var beside []string
		for _, d := range datacrypt.Classes() {
			if rel, ok := strings.CutPrefix(d.Path, "../"); ok && d.Class != datacrypt.None {
				beside = append(beside, rel)
				if err := os.MkdirAll(filepath.Join(filepath.Dir(state), rel), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(state), rel, "used"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if len(beside) == 0 {
			t.Fatal("the list encrypts nothing beside the state directory")
		}
		left := func() (names []string) {
			for _, rel := range beside {
				if _, err := os.Stat(filepath.Join(filepath.Dir(state), rel, "used")); err == nil {
					names = append(names, rel)
				}
			}
			return names
		}
		var out bytes.Buffer
		if did, err := bootState(bin, crypt, run, state, persist, false, &out); err != nil || did || !slices.Equal(left(), beside) {
			t.Fatalf("%q: no wipe: wiped %v, %v; left %q", crypt, did, err, left())
		}
		if err := wipe.Request(persist, wipe.FromSettings); err != nil {
			t.Fatal(err)
		}
		did, err := bootState(bin, crypt, run, state, persist, true, &out)
		if err != nil || !did {
			t.Fatalf("%q: wiped %v: %v\n%s", crypt, did, err, out.String())
		}
		if crypt == "" {
			if !slices.Equal(left(), beside) {
				t.Errorf("without encryption the wipe removed %q of %q", left(), beside)
			}
			continue
		}
		if got := left(); len(got) > 0 {
			t.Errorf("the wipe left %q", got)
		}
		raw, _ := os.ReadFile(filepath.Join(run, "at-start"))
		for _, rel := range beside {
			if slices.Contains(strings.Fields(string(raw)), rel) {
				t.Errorf("phone-datakeys started with %s still there:\n%s", rel, raw)
			}
		}
	}
}

func TestBootStateWithoutEncryption(t *testing.T) {
	bin, run, state, persist := dataKeysPhone(t)
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if did, err := bootState(bin, "", run, state, persist, true, &out); err != nil || !did || dataKeysLog(run) != "" || out.Len() != 0 {
		t.Errorf("wiped %v: %v; phone-datakeys ran:\n%s", did, err, dataKeysLog(run))
	}
}

// A unit phone-datakeys holds back fails the boot, as a phone's would not
// start, and so does phone-datakeys failing; the restart's stop failing
// leaves the state as it was.
func TestBootStateFailsWherePhoneDatakeysDoes(t *testing.T) {
	bin, run, state, persist := dataKeysPhone(t)
	os.WriteFile(filepath.Join(run, "held"), nil, 0o600)
	var out bytes.Buffer
	_, err := bootState(bin, "iv_ino_lblk_64", run, state, persist, false, &out)
	if err == nil || err.Error() != "phone-datakeys held back phone-keystored.service (keystore/ce: no ce key)" {
		t.Errorf("held: %v", err)
	}
	os.RemoveAll(datacrypt.HeldDir(run))

	os.WriteFile(filepath.Join(run, "fail"), nil, 0o600)
	if err := wipe.Request(persist, wipe.FromSettings); err != nil {
		t.Fatal(err)
	}
	_, err = bootState(bin, "iv_ino_lblk_64", run, state, persist, true, &out)
	if err == nil || err.Error() != "phone-datakeys stop: exit status 1" {
		t.Errorf("failing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "keystore/data-keys")); err != nil || !wipe.Requested(persist) {
		t.Errorf("the state wiped after a failed stop: %v", err)
	}
}
