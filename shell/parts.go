package shell

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// extraPartName is what the emulator's boot passes on as a part's name
// (selftest-boot.sh's phone.selftest-parts).
var extraPartName = regexp.MustCompile(`^[a-z0-9_-]+$`)

// ExtraParts checks a product's own selftest parts (phone-shell --extra,
// make yocto-selftest SELFTEST_EXTRA; yocto/selftest-plan.py's --extra
// checks them alike) before they join the scenario script: nothing but
// comments before their first "#part" line, parts and cases named as none
// of the scenario's, each case once, and each case's first step a
// require-app, so that it is skipped on an image without the product's app.
func ExtraParts(script, extra string) error {
	parts, err := ScriptParts(script)
	if err != nil {
		return err
	}
	cases := map[string]bool{}
	for _, l := range strings.Split(script, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(l), "== "); ok {
			cases[name] = true
		}
	}
	part, name, first := "", "", false
	for i, l := range strings.Split(extra, "\n") {
		t := strings.TrimSpace(l)
		if p, ok := strings.CutPrefix(t, partMark); ok {
			if first {
				return fmt.Errorf("case %q has no steps: its first must be require-app", name)
			}
			part, name = strings.TrimSpace(p), ""
			switch {
			case !extraPartName.MatchString(part):
				return fmt.Errorf("line %d: part %q: a part's name is lower-case letters, digits, - and _", i+1, part)
			case slices.Contains(parts, part):
				return fmt.Errorf("line %d: part %q is one of the scenario's", i+1, part)
			}
			continue
		}
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		c, isCase := strings.CutPrefix(t, "== ")
		switch {
		case part == "":
			return fmt.Errorf("line %d: %q before the first %q line", i+1, t, strings.TrimSpace(partMark))
		case name == "" && !isCase:
			return fmt.Errorf("line %d: %q before the first case of part %q", i+1, t, part)
		}
		if isCase {
			if first {
				return fmt.Errorf("case %q has no steps: its first must be require-app", name)
			}
			if cases[c] {
				return fmt.Errorf("line %d: case %q is the scenario's or another before it", i+1, c)
			}
			cases[c], name, first = true, c, true
			continue
		}
		if first {
			if id, ok := strings.CutPrefix(t, "require-app "); !ok || strings.TrimSpace(id) == "" {
				return fmt.Errorf("line %d: case %q begins with %q: a product's case begins with require-app <app-id>", i+1, name, t)
			}
			first = false
		}
	}
	if first {
		return fmt.Errorf("case %q has no steps: its first must be require-app", name)
	}
	if part == "" {
		return fmt.Errorf("no %q line: nothing to add", strings.TrimSpace(partMark))
	}
	return nil
}

// ScriptParts are the names of a script's parts (its "#part <name>"
// lines), in the order they first appear; a case above the first such line
// is refused.
func ScriptParts(script string) ([]string, error) {
	var names []string
	seen := false
	for i, l := range strings.Split(script, "\n") {
		t := strings.TrimSpace(l)
		if name, ok := strings.CutPrefix(t, partMark); ok {
			seen = true
			if name = strings.TrimSpace(name); !slices.Contains(names, name) {
				names = append(names, name)
			}
			continue
		}
		if strings.HasPrefix(t, "== ") && !seen {
			return nil, fmt.Errorf("line %d: a case before the first %q line", i+1, strings.TrimSpace(partMark))
		}
	}
	return names, nil
}

// SelectParts is the script with the cases of the named parts only, each
// at its line number: the lines before the first part (the boot) and those
// of the named parts stay, the others are blank. The first named part
// begins at the idle screen the boot leaves (an "at sys.idle" step on the
// script's first "#part" line when another part comes first there). Each
// named part's "#part" line stays where the script goes to it from the
// boot or another named part, so a case goes on from the cases above it in
// its own part only (require-previous) and from what they left in the
// Shell (partstate.go), as in the whole script. Where the script comes back
// to a named part after parts not named, a partAgain line stands.
func SelectParts(script string, names []string) (string, error) {
	all, err := ScriptParts(script)
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if !slices.Contains(all, n) {
			return "", fmt.Errorf("the script has no part %q (it has %s)", n, strings.Join(all, ", "))
		}
	}
	lines := strings.Split(script, "\n")
	out := make([]string, len(lines))
	cur, last, first, away := "", "", -1, false
	for i, l := range lines {
		name, mark := strings.CutPrefix(strings.TrimSpace(l), partMark)
		if !mark {
			if first < 0 || slices.Contains(names, cur) {
				out[i] = l
			}
			continue
		}
		if first < 0 {
			first = i
		}
		cur = strings.TrimSpace(name)
		if !slices.Contains(names, cur) {
			away = last != ""
			continue
		}
		if last == "" && i != first {
			out[first] = "at sys.idle 5000"
		}
		switch {
		case cur != last:
			out[i] = l
		case away:
			out[i] = partAgain + cur
		}
		last, away = cur, false
	}
	return strings.Join(out, "\n"), nil
}

// partAgain marks, in a script SelectParts made, where the script comes
// back to a part after others. Run serially in one Shell, the part ended
// there (leave), and what the cases --only left out would have taken away
// went (listsBack, settingsBack); an --only run takes it away there too.
// With the parts at once, the elderly day's call to a contact found three
// where it wants two: the contact the phone part's first case adds, which a
// later case of that stretch deletes.
const partAgain = "#part-again "
