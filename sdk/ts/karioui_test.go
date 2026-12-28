package ts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// KarioUI's Choice lists as many values beside its row as the system's
// menu does, and gives a page to a longer list where the system would
// open the Options menu; the test library's OK opens the one or the other
// where the system does.
func TestKarioUIChoiceMenuMax(t *testing.T) {
	src, err := Source("@kario/ui")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("const CHOICE_MENU_MAX = %d;", ui.ChoiceMenuMax); !strings.Contains(string(src), want) {
		t.Errorf("karioui/index.ts has no %q", want)
	}
	test, err := Source("@kario/test")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("const CHOICE_MENU_MAX = %d;", ui.ChoiceMenuMax); !strings.Contains(string(test), want) {
		t.Errorf("kariotest/index.ts has no %q", want)
	}
}

// KarioUI's KeyLongOK, the key of an action OK held runs, is the system's.
func TestKarioUIKeyLongOK(t *testing.T) {
	src, err := Source("@kario/ui")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("export const KeyLongOK: SystemKey = %q;", ui.KeyLongOK); !strings.Contains(string(src), want) {
		t.Errorf("karioui/index.ts has no %q", want)
	}
}

// What a literal Act carries, act takes as an option (22-developer-api.md
// §9.7: a Choice's value in force is checked either way).
func TestKarioUIActOptions(t *testing.T) {
	src, err := Source("@kario/ui")
	if err != nil {
		t.Fatal(err)
	}
	body := regexp.MustCompile(`(?s)\nexport interface Act \{\n(.*?)\n\}\n`).FindSubmatch(src)
	pick := regexp.MustCompile(`\nexport type ActOptions = Pick<Act, ([^>]*)>;`).FindSubmatch(src)
	if body == nil || pick == nil {
		t.Fatal("karioui/index.ts has no interface Act or type ActOptions = Pick<Act, …>")
	}
	var optional, picked []string
	for _, m := range regexp.MustCompile(`(?m)^\s*readonly (\w+)\?:`).FindAllSubmatch(body[1], -1) {
		optional = append(optional, string(m[1]))
	}
	for _, m := range regexp.MustCompile(`"(\w+)"`).FindAllSubmatch(pick[1], -1) {
		picked = append(picked, string(m[1]))
	}
	slices.Sort(optional)
	slices.Sort(picked)
	if len(optional) == 0 || !slices.Equal(optional, picked) {
		t.Errorf("ActOptions picks %v, Act's optional members are %v", picked, optional)
	}
}
