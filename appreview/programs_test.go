package appreview

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kario-os/kario/tools/prebuilt"
)

// ordinaryRuleStrings are rule strings Kario's own programs hold for
// their own ends or in a library's data, each only a part of a rule that
// needs more: phone-shell holds them too, and no anti-virus has taken it
// for malware.
var ordinaryRuleStrings = map[string]string{
	"sms_fraud $send": "the capability's name (ui.CapSMSSend)",
	"sms_fraud $kw1":  "a word of brotli's dictionary (adscan's decoder)",
	"sms_fraud $kw2":  "the RPC's subscribe (wire, svc)",
}

// The programs that link this package hold none of rules/kario.yar's
// strings as they are: a host's anti-virus takes a program holding a
// miner's pool URL or a reverse shell's command line for that malware and
// removes or kills it, as Tencent Cloud's YunJing did to phone-review and
// appreview.test on the build host (2026-12-14 to 16). Scanned are this
// test program, and phone-review and phone-storesrv as go build makes
// them, for each text string (anywhere, not only as a whole word; in any
// case where the rule ignores case), hex string and regular expression. A
// program's own ELF header, at its first byte, is no string it holds.
func TestProgramsHoldNoRuleStrings(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("rules", "kario.yar"))
	if err != nil {
		t.Fatal(err)
	}
	rules, skipped, err := ParseRules(string(src))
	if err != nil || len(skipped) > 0 {
		t.Fatalf("rules/kario.yar: skipped %v, %v", skipped, err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	progs := []string{self}
	if testing.Short() {
		t.Log("-short: phone-review and phone-storesrv not built")
	} else {
		dir := t.TempDir()
		build := exec.Command("go", "build", "-o", dir+string(filepath.Separator), "./cmd/phone-review", "./cmd/phone-storesrv")
		build.Dir = prebuilt.Root()
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		progs = append(progs, filepath.Join(dir, "phone-review"), filepath.Join(dir, "phone-storesrv"))
	}
	for _, prog := range progs {
		raw, err := os.ReadFile(prog)
		if err != nil {
			t.Fatal(err)
		}
		raw = raw[1:]
		low := make([]byte, len(raw))
		for i, c := range raw {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			low[i] = c
		}
		name := filepath.Base(prog)
		found := 0
		for _, r := range rules {
			for _, s := range r.strs {
				id := r.Name + " " + s.id
				if !holds(raw, low, s) {
					continue
				}
				if why, ok := ordinaryRuleStrings[id]; ok {
					t.Logf("%s holds %s, %s", name, id, why)
					continue
				}
				found++
				t.Errorf("%s holds rules/kario.yar's %s", name, id)
			}
		}
		t.Logf("%s: %d bytes, %d rule strings", name, len(raw)+1, found)
	}
}

func holds(raw, low []byte, s yaraString) bool {
	switch {
	case s.re != nil:
		return s.re.Match(raw)
	case s.hex != nil:
		return hexAt(raw, s.hex)
	}
	hay := raw
	if s.nocase {
		hay = low
	}
	for _, p := range s.pats {
		if bytes.Contains(hay, p) {
			return true
		}
	}
	return false
}
