package shell

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// A product's own parts (phone-shell --extra) come after the scenario's
// only as parts of their own whose every case begins with require-app, so
// that an image without the product's app skips them; anything else is
// refused, naming the line (yocto/selftest-plan.py refuses the same).
func TestExtraPartsRules(t *testing.T) {
	const scenario = "# the boot\nsleep 10\n#part phone\n== call\nkey f4\n#part cts\n== probe\nkey f4\n"
	ok := "# Feiqian's timings\n\n#part wallet\n== code\nrequire-app com.phone.wallet\nkey enter\n" +
		"# recorded only\n== scan\n\nrequire-app com.phone.wallet\nrecord com.phone.wallet PHONE-WALLET-TIMING: scan-confirm\n" +
		"#part wallet-pay\n== pay\nrequire-app com.phone.wallet\n"
	if err := ExtraParts(scenario, ok); err != nil {
		t.Fatalf("refused %v:\n%s", err, ok)
	}
	for _, tc := range []struct{ extra, want string }{
		{"key f4\n#part wallet\n== code\nrequire-app com.phone.wallet\n", `line 1: "key f4" before the first "#part" line`},
		{"== code\nrequire-app com.phone.wallet\n", `line 1: "== code" before the first "#part" line`},
		{"#part phone\n== code\nrequire-app com.phone.wallet\n", `line 1: part "phone" is one of the scenario's`},
		{"#part Wallet pay\n== code\nrequire-app com.phone.wallet\n", `line 1: part "Wallet pay": a part's name is lower-case letters, digits, - and _`},
		{"#part wallet\n== call\nrequire-app com.phone.wallet\n", `line 2: case "call" is the scenario's or another before it`},
		{"#part wallet\n== code\nrequire-app com.phone.wallet\n#part more\n== code\nrequire-app com.phone.wallet\n", `line 5: case "code" is the scenario's or another before it`},
		{"#part wallet\n== code\nkey enter\nrequire-app com.phone.wallet\n", `line 3: case "code" begins with "key enter": a product's case begins with require-app <app-id>`},
		{"#part wallet\n== code\ncovers pay.pay\nrequire-app com.phone.wallet\n", `line 3: case "code" begins with "covers pay.pay"`},
		{"#part wallet\n== code\nrequire-app\n", `line 3: case "code" begins with "require-app"`},
		{"#part wallet\n== code\n== scan\nrequire-app com.phone.wallet\n", `case "code" has no steps: its first must be require-app`},
		{"#part wallet\n== code\n", `case "code" has no steps: its first must be require-app`},
		{"#part wallet\n== code\n#part more\n== scan\nrequire-app com.phone.wallet\n", `case "code" has no steps: its first must be require-app`},
		{"#part wallet\nkey f4\n== code\nrequire-app com.phone.wallet\n", `line 2: "key f4" before the first case of part "wallet"`},
		{"# nothing here\n", `no "#part" line: nothing to add`},
	} {
		err := ExtraParts(scenario, tc.extra)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ExtraParts(%q) = %v, want %q", tc.extra, err, tc.want)
		}
	}
	if err := ExtraParts("== early\n#part a\n", ok); err == nil {
		t.Error("a scenario with a case before its first part taken")
	}
}

// record prints the next whole line holding its text that the case added
// to the log, each once: none from before the case, none still being
// written, the Shell's traces of the script's steps not either; each text
// reads on from its own last record, and the step fails only when no such
// line comes, whatever the lines say.
func TestRecordStep(t *testing.T) {
	var out strings.Builder
	r := &Runner{C: snapCore(t), Out: &out}
	wallet := filepath.Join(r.C.cfg.RunDir, "com.phone.wallet.log")
	shellLog := filepath.Join(r.C.cfg.RunDir, "shell.log")
	if err := os.WriteFile(wallet, []byte("PHONE-WALLET-TIMING: code-shown-warm 9 via=home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shellLog, []byte("2026/12/20 10:00:00 spawned com.phone.wallet pid=6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.caseLogs = r.logEnds()
	appendTo := func(path, text string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	appendTo(wallet, "PHONE-WALLET-TIMING: code-shown-cold 812 seed=new\ncom.phone.wallet: 2026/12/20 10:00:01 seed fetched\n"+
		"PHONE-WALLET-TIMING: code-shown-warm 41 via=shortcut seed=kept\nPHONE-WALLET-TIMING: code-shown-warm 38 via=home seed=kept\n"+
		"PHONE-WALLET-TIMING: code-shown-warm 4")
	var want []string
	for _, s := range []struct{ arg, line string }{
		{"com.phone.wallet PHONE-WALLET-TIMING: code-shown-warm", "PHONE-WALLET-TIMING: code-shown-warm 41 via=shortcut seed=kept"},
		{"com.phone.wallet PHONE-WALLET-TIMING: code-shown-warm", "PHONE-WALLET-TIMING: code-shown-warm 38 via=home seed=kept"},
		{"com.phone.wallet PHONE-WALLET-TIMING: code-shown-cold", "PHONE-WALLET-TIMING: code-shown-cold 812 seed=new"},
	} {
		if err := r.step("record", s.arg); err != nil {
			t.Fatalf("record %s: %v\n%s", s.arg, err, out.String())
		}
		want = append(want, recordMark+"com.phone.wallet: "+s.line)
	}
	if err := r.step("record", "com.phone.wallet PHONE-WALLET-TIMING: code-shown-warm 200"); err == nil ||
		!strings.Contains(err.Error(), `no line holding "PHONE-WALLET-TIMING: code-shown-warm" added to com.phone.wallet.log`) {
		t.Fatalf("a line still being written, or one from before the case, recorded: %v\n%s", err, out.String())
	}
	appendTo(wallet, "0 via=home seed=kept\n")
	if err := r.step("record", "com.phone.wallet PHONE-WALLET-TIMING: code-shown-warm"); err != nil {
		t.Fatalf("the line once whole: %v", err)
	}
	want = append(want, recordMark+"com.phone.wallet: PHONE-WALLET-TIMING: code-shown-warm 40 via=home seed=kept")
	appendTo(shellLog, "2026/12/20 10:00:02 script 7: record shell spawned com.phone.wallet\n2026/12/20 10:00:02 spawned com.phone.wallet pid=9\n")
	if err := r.step("record", "shell spawned com.phone.wallet"); err != nil {
		t.Fatal(err)
	}
	want = append(want, recordMark+"shell: 2026/12/20 10:00:02 spawned com.phone.wallet pid=9")
	if got := strings.Split(strings.TrimSpace(out.String()), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("printed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, arg := range []string{"", "com.phone.wallet", "com.phone.wallet 300"} {
		if err := r.step("record", arg); err == nil || !strings.HasPrefix(err.Error(), "record <app-id|service|shell> <text>") {
			t.Errorf("record %q: %v", arg, err)
		}
	}
}

// An extra part runs after the scenario's like one of its own, from the
// boot when it runs alone (the emulator's --parts): a case whose app the
// phone lacks is skipped and says why, one whose app is there runs, and a
// record step takes no line the log had before its case.
func TestExtraPartRuns(t *testing.T) {
	if !alone(t) {
		return
	}
	const scenario = "sleep 10\n#part a\n== a1\nsleep 10\n"
	const extra = "#part product\n== the app is not there\nrequire-app com.example.absent\nkey f4\n" +
		"== the app is there\nrequire-app test.still\nsleep 10\n" +
		"== recorded before the case\nrequire-app test.still\nrecord test.still PHONE-TEST-TIMING: shown 300\n"
	if err := ExtraParts(scenario, extra); err != nil {
		t.Fatal(err)
	}
	whole := scenario + "\n" + extra
	part, err := SelectParts(whole, []string{"product"})
	if err != nil {
		t.Fatal(err)
	}
	const product = "the app is not there SKIP, the app is there PASS, recorded before the case FAIL"
	for _, s := range []struct{ name, script, cases string }{
		{"whole", whole, "a1 PASS, " + product},
		{"its part alone", part, product},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := snapCore(t)
			if err := os.WriteFile(filepath.Join(c.cfg.RunDir, "test.still.log"), []byte("PHONE-TEST-TIMING: shown 12\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			r.Run(s.script)
			if got := caseLine(r.Cases); got != s.cases {
				t.Fatalf("cases %s, want %s\n%s", got, s.cases, out.String())
			}
			n := len(r.Cases)
			if m := r.Cases[n-3].Message; m != "needs app com.example.absent" {
				t.Errorf("the skipped case says %q", m)
			}
			if m := r.Cases[n-1].Message; !strings.Contains(m, `no line holding "PHONE-TEST-TIMING: shown" added to test.still.log`) {
				t.Errorf("the record step failed with %q", m)
			}
			if strings.Contains(out.String(), recordMark) {
				t.Errorf("a line from before the case recorded:\n%s", out.String())
			}
		})
	}
}

// gridCore is a Core whose main menu has nine apps and then the Tools
// folder, with extra apps of a product's before the folder.
func gridCore(t *testing.T, extra int) *Core {
	t.Helper()
	root := t.TempDir()
	run, err := os.MkdirTemp("", "pick-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	app := func(id, name, more string) {
		t.Helper()
		dir := filepath.Join(root, "apps", id)
		_ = os.MkdirAll(dir, 0o755)
		m := fmt.Sprintf(`{"id":%q,"name":%q,"exec":"none",%s}`, id, name, more)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(m), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 9; i++ {
		app(fmt.Sprintf("test.a%d", i), fmt.Sprintf("A%d", i), fmt.Sprintf(`"order":%d`, i))
	}
	app("test.calc", "Calculator", `"order":40,"folder":"tools"`)
	for i := 1; i <= extra; i++ {
		app(fmt.Sprintf("test.extra%d", i), fmt.Sprintf("Extra %d", i), fmt.Sprintf(`"order":%d`, 10+i))
	}
	c, err := New(Config{W: 40, H: 24, AppsDir: filepath.Join(root, "apps"), AppBinDir: filepath.Join(root, "bin"), RunDir: run,
		StateDir: filepath.Join(root, "state"), FreezeAfter: -1, Log: testLog(t)})
	if err != nil {
		t.Fatal(err)
	}
	jobsWritten(t, c)
	t.Cleanup(c.Shutdown)
	return c
}

// A product's own apps on the main menu (Hongyan and Feiqian, order 10
// and 20) come before its folders: on the business phone's emulator image
// Tools moved from * to #, and the cases that typed its key failed
// (wti-selftestextra, 212/216). pick types the key the tile has wherever it
// is, and past the last key moves there with the arrows (the elderly
// user's Settings, 13th); require-no-app skips the case about the grid's
// own positions where a product's app is.
func TestPickOnTheMenuWithAProductsApps(t *testing.T) {
	if !alone(t) {
		return
	}
	for _, tc := range []struct {
		name  string
		extra int
		key   string
	}{
		{"this repository's apps", 0, "*"},
		{"two of a product's", 2, "#"},
		{"three of a product's", 3, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := gridCore(t, tc.extra)
			var out strings.Builder
			r := &Runner{C: c, Out: &out}
			tools := c.folderScreen("tools").Title
			for _, s := range [][2]string{{"at", "sys.idle 8000"}, {"key", "enter"}, {"at", "sys.menu"}} {
				if err := r.step(s[0], s[1]); err != nil {
					t.Fatalf("%s %s: %v", s[0], s[1], err)
				}
			}
			if p := pickOn(c, tools); p.key != tc.key || p.arrows != (tc.key == "") || p.arrows && len(p.keys) == 0 {
				t.Fatalf("%s's key %q, arrows %v %v; want key %q (tiles %v)", tools, p.key, p.arrows, p.keys, tc.key, p.titles)
			}
			if err := r.step("pick", tools); err != nil {
				t.Fatal(err)
			}
			if err := r.step("at", "sys.folder:tools 2000"); err != nil {
				t.Fatal(err)
			}
			r.Run("== the grid's own positions\nrequire-no-app test.none test.extra2\nsleep 10\n")
			want, why := "the grid's own positions PASS", ""
			if tc.extra >= 2 {
				want, why = "the grid's own positions SKIP", "needs no app test.extra2: this phone has it"
			}
			if got := caseLine(r.Cases); got != want || r.Cases[0].Message != why {
				t.Errorf("%s (%q), want %s (%q)\n%s", got, r.Cases[0].Message, want, why, out.String())
			}
		})
	}
}

// gridKeys moves as moveInGrid does: a row with one below it is full, the
// last may not be.
func TestGridKeys(t *testing.T) {
	for _, tc := range []struct {
		from, to, cols int
		want           string
	}{
		{0, 12, 3, "down down down down"},
		{0, 12, 4, "down down down"},
		{2, 4, 3, "left down"},
		{12, 0, 3, "up up up up"},
		{13, 2, 4, "up up up right"},
		{5, 3, 3, "left left"},
		{4, 4, 3, ""},
	} {
		if got := strings.Join(gridKeys(tc.from, tc.to, tc.cols), " "); got != tc.want {
			t.Errorf("%d to %d in %d columns: %q, want %q", tc.from, tc.to, tc.cols, got, tc.want)
		}
	}
}

// A second app taking a request puts a chooser in front of it: pick types
// the digit of the app named so; where one app takes it, no chooser comes
// and that app in front is enough. On a list (the card pack's default
// payment app, its express transit card, with a product's cards among
// them) it moves the focus to the row named so and presses OK.
func TestPickOnAChooserAndAList(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if err := r.step("at", "sys.idle 8000"); err != nil {
		t.Fatal(err)
	}
	app := func(id, name string, s ...ui.Screen) *App {
		a := &App{M: &Manifest{ID: id, Name: name}, running: true, ready: true, out: make(chan outbound, 64)}
		for _, s := range s {
			a.stack = append(a.stack, newView(s))
		}
		return a
	}
	wallet, sample := app("test.wallet", "Wallet"), app("test.paysample", "Pay sample", ui.Screen{ID: "main"})
	chose := ""
	c.pushOverlay(&shareOverlay{from: c.sys, title: "Which app to pay?", targets: []*App{wallet, sample},
		done: func(a *App) {
			if a != nil {
				chose = a.M.ID
			}
		}})
	if err := r.step("pick", "Pay sample"); err != nil || chose != "test.paysample" {
		t.Fatalf("the chooser: %v, chose %q", err, chose)
	}
	t.Cleanup(func() { c.fg = nil })
	c.fg = sample
	if err := r.step("pick", "Pay sample 500"); err != nil {
		t.Fatalf("the one app taking it, in front: %v", err)
	}
	cards := app("test.cards", "Cards", ui.Screen{ID: "pay", Title: "Default payment app", Body: []ui.Node{
		{Kind: ui.KindItem, ID: "pay:wallet", Title: "Wallet", Actions: pick},
		{Kind: ui.KindText, Text: "a line between them"},
		{Kind: ui.KindItem, ID: "pay:sample", Title: "Pay sample", Actions: pick},
	}})
	c.fg = cards
	if err := r.step("pick", "Pay sample"); err != nil || cards.top().focus != "pay:sample" {
		t.Fatalf("the list: %v, the focus on %q", err, cards.top().focus)
	}
	var sent []string
	for len(cards.out) > 0 {
		raw, _ := json.Marshal((<-cards.out).m)
		sent = append(sent, string(raw))
	}
	if !strings.Contains(strings.Join(sent, "\n"), `"pay:sample"`) {
		t.Errorf("no OK on the row: the app got %v", sent)
	}
	if err := r.step("pick", "Nothing 300"); err == nil || !strings.Contains(err.Error(), "nothing titled Nothing on test.cards/pay (Wallet, Pay sample)") {
		t.Errorf("a name not there: %v", err)
	}
}

// OK on a choice row opens its values in a menu beside it (the card pack's
// express transit card): pick moves the menu onto the value named so, the
// one in force (ticked) too, and presses OK, which sends the app that
// value's action; a name not among them fails, naming them. Before, pick
// looked for the name on the page under the menu and never found it.
func TestPickBesideAChoiceRow(t *testing.T) {
	if !alone(t) {
		return
	}
	c := snapCore(t)
	var out strings.Builder
	r := &Runner{C: c, Out: &out}
	if err := r.step("at", "sys.idle 8000"); err != nil {
		t.Fatal(err)
	}
	cards := &App{M: &Manifest{ID: "test.cards", Name: "Cards"}, running: true, ready: true, out: make(chan outbound, 64)}
	cards.stack = append(cards.stack, newView(ui.Screen{ID: "cards", Title: "Cards", Focus: "express", Body: []ui.Node{
		{Kind: ui.KindItem, ID: "card:metro", Title: "1. Metro", Actions: pick},
		{Kind: ui.KindItem, ID: "express", Title: "Express transit card", Trailing: "Metro", Actions: []ui.Action{
			{ID: "x:", Label: "None"}, {ID: "x:metro", Label: "Metro", Checked: true}, {ID: "x:bus", Label: "Bus"}}},
	}}))
	t.Cleanup(func() { c.fg = nil })
	c.fg = cards
	if err := r.step("key", "enter"); err != nil {
		t.Fatal(err)
	}
	if m, ok := overlayOf[*menuOverlay](c); !ok || m.anchor != "express" {
		t.Fatal("OK on the row opened no menu beside it")
	}
	for _, tc := range []struct{ name, keys string }{{"None", "up"}, {"Metro", ""}, {"Bus", "down"}} {
		if p := pickOn(c, tc.name); !p.arrows || strings.Join(p.keys, " ") != tc.keys || strings.Join(p.titles, ", ") != "None, Metro, Bus" {
			t.Errorf("%s: arrows %v %q on %s (%v), want %q", tc.name, p.arrows, p.keys, p.where, p.titles, tc.keys)
		}
	}
	if err := r.step("pick", "Tram 300"); err == nil || !strings.Contains(err.Error(), "nothing titled Tram on the menu of Express transit card on test.cards/cards (None, Metro, Bus)") {
		t.Errorf("a name not there: %v", err)
	}
	if err := r.step("pick", "Bus"); err != nil {
		t.Fatal(err)
	}
	if _, ok := overlayOf[*menuOverlay](c); ok {
		t.Error("the menu stayed")
	}
	var sent []string
	for len(cards.out) > 0 {
		if m := (<-cards.out).m; m.T == ui.MsgAction {
			sent = append(sent, m.Node+" "+m.Action)
		}
	}
	if strings.Join(sent, "; ") != "express x:bus" {
		t.Errorf("the app got %q, want express x:bus", sent)
	}
}
