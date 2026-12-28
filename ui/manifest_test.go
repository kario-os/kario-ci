package ui

import (
	"strings"
	"testing"
)

func TestManifestRules(t *testing.T) {
	for id, ok := range map[string]bool{"com.example.notes": true, "org.example.my_app": true, "notes": false, "com.example.2048": false,
		"Com.example.notes": false, "com.example.": false, "system.update": false} {
		if err := CheckAppID(id); (err == nil) != ok {
			t.Errorf("CheckAppID(%q): %v", id, err)
		}
	}

	cmds := func(n int, label, arg string) []AppCommand {
		out := make([]AppCommand, n)
		for i := range out {
			out[i] = AppCommand{ID: "c", Label: label, Arg: arg}
		}
		return out
	}
	system := func(l string) bool { return strings.Contains(strings.ToLower(l), "system") }
	for _, c := range []struct {
		name string
		cmds []AppCommand
		ok   bool
	}{
		{"eight", cmds(MaxCommands, "New note", "new"), true},
		{"nine", cmds(MaxCommands+1, "New note", "new"), false},
		{"no label", cmds(1, "", "new"), false},
		{"16 characters", cmds(1, strings.Repeat("\u00e9", MaxCommandLabel), ""), true},
		{"17 characters", cmds(1, strings.Repeat("a", MaxCommandLabel+1), ""), false},
		{"a long deep link", cmds(1, "Open", strings.Repeat("a", MaxCommandArg+1)), false},
		{"a system label", cmds(1, "System cleaner", ""), false},
	} {
		if err := CheckCommands(c.cmds, system); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if err := CheckCommands(cmds(1, "System cleaner", ""), nil); err != nil {
		t.Errorf("no reserved words: %v", err)
	}
	for s, want := range map[string]bool{"System cleaner": true, "SISTEMA": true, "Ajustes del sistema": true, "\u7cfb\u7edf\u6e05\u7406": true,
		"\u7cfb\u7d71": true, "Notes": false, "Calculator": false} {
		if HasSystemWord(s) != want {
			t.Errorf("HasSystemWord(%q) is not %v", s, want)
		}
	}

	if CheckStoreID("com.phone.notes") == nil || CheckStoreID("com.phonebook.notes") != nil || CheckStoreID("com.example.notes") != nil {
		t.Error("CheckStoreID: com.phone. only")
	}
	for v, ok := range map[string]bool{"1": true, "1.0": true, "2.13.1": true, "1.2.3.4.5.6.7.8": true, "": false, "1.0-beta": false,
		"v1.0": false, "1..0": false, "1.2.3.4.5.6.7.8.9": false, "1234567890": false} {
		if err := CheckStoreVersion(v); (err == nil) != ok {
			t.Errorf("CheckStoreVersion(%q): %v", v, err)
		}
	}
	if CheckFiling(strings.Repeat("1", MaxFiling)) != nil || CheckFiling(strings.Repeat("1", MaxFiling+1)) == nil {
		t.Error("CheckFiling: at most MaxFiling bytes")
	}

	for _, c := range []struct {
		d  IntentDecl
		ok bool
	}{
		{IntentDecl{"pay", "Pay"}, true},
		{IntentDecl{"share.text", "\u5206\u4eab\u5230\u8fd9\u91cc\u5427\u5427"}, true},
		{IntentDecl{"pay", "Pay with it"}, false},
		{IntentDecl{"pay", ""}, false},
		{IntentDecl{"Pay", "Pay"}, false},
		{IntentDecl{"1pay", "Pay"}, false},
		{IntentDecl{strings.Repeat("a", 33), "Pay"}, false},
	} {
		if err := CheckIntents([]IntentDecl{c.d}); (err == nil) != c.ok {
			t.Errorf("CheckIntents(%+v): %v", c.d, err)
		}
	}
	if err := CheckIntents(make([]IntentDecl, MaxIntents+1)); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("nine intents: %v", err)
	}
}
