package ui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// A manifest's id, commands and intents (22-developer-api.md §1), checked
// alike by the installer, the store's review and kario manifest check, so
// that what one accepts the others do too.

const (
	MaxCommands     = 8
	MaxCommandLabel = 16 // characters
	MaxCommandArg   = 256
	MaxIntents      = 8
	MaxIntentLabel  = 8 // characters
)

// AppIDPattern is an app id: a reverse domain name whose every part starts
// with a letter.
var AppIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

var intentAction = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,31}$`)

// AppCommand is one contributed command: its label in the palette and the
// deep link it opens the app with.
type AppCommand struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Arg   string `json:"arg"`
}

// IntentDecl is an action an app's manifest says it handles.
type IntentDecl struct {
	Action string `json:"action"`
	Label  string `json:"label"`
}

// CheckAppID: an id of AppIDPattern outside system., the system's own (it
// signs update reports, say).
func CheckAppID(id string) error {
	switch {
	case !AppIDPattern.MatchString(id):
		return fmt.Errorf("app id %q is not a reverse domain name like com.example.notes", id)
	case strings.HasPrefix(id, "system."):
		return fmt.Errorf("app id %q: system. is the system's own", id)
	}
	return nil
}

// SystemWords are the word System in each language the system offers, in
// lower case, as the Shell's catalogs have it (its TestSystemWords holds
// them to the catalogs): the titles of the system's own dialogs hold it.
var SystemWords = []string{"system", "sistema", "\u7cfb\u7edf", "\u7cfb\u7d71"}

// HasSystemWord says whether s holds one of SystemWords, in any case.
func HasSystemWord(s string) bool {
	s = strings.ToLower(s)
	return slices.ContainsFunc(SystemWords, func(w string) bool { return strings.Contains(s, w) })
}

// CheckCommands: at most MaxCommands, each with a label of 1 to
// MaxCommandLabel characters and a deep link of at most MaxCommandArg
// bytes. reserved, when not nil, refuses labels that copy the system's
// own: HasSystemWord for the store's review and kario, the installer's
// reservedTitle, which reads the same words from its catalogs.
func CheckCommands(cmds []AppCommand, reserved func(string) bool) error {
	if len(cmds) > MaxCommands {
		return fmt.Errorf("at most %d commands", MaxCommands)
	}
	for _, c := range cmds {
		if c.Label == "" || utf8.RuneCountInString(c.Label) > MaxCommandLabel || len(c.Arg) > MaxCommandArg || reserved != nil && reserved(c.Label) {
			return fmt.Errorf("command %q: a label of 1–%d characters (not a system one) and a deep link of at most %d bytes", c.ID, MaxCommandLabel, MaxCommandArg)
		}
	}
	return nil
}

// CheckIntents: at most MaxIntents, each an action like pay or share.text
// with a label of 1 to MaxIntentLabel characters.
func CheckIntents(intents []IntentDecl) error {
	if len(intents) > MaxIntents {
		return fmt.Errorf("at most %d intents", MaxIntents)
	}
	for _, d := range intents {
		if !intentAction.MatchString(d.Action) || d.Label == "" || utf8.RuneCountInString(d.Label) > MaxIntentLabel {
			return fmt.Errorf("intent %q: an action like pay or share.text and a label of 1–%d characters", d.Action, MaxIntentLabel)
		}
	}
	return nil
}

// What the Kario store's review requires besides, which a sideloaded app
// need not meet: kario manifest check -store and kario build -store apply
// it too.

// MaxFiling bounds a manifest's APP filing number, in bytes.
const MaxFiling = 64

// StoreVersionPattern is a version the store takes: dotted numbers, which
// it compares.
var StoreVersionPattern = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,9}){0,7}$`)

// CheckStoreID: no id under com.phone., the system image's.
func CheckStoreID(id string) error {
	if strings.HasPrefix(id, "com.phone.") {
		return fmt.Errorf("app id %q: com.phone. is the system image's", id)
	}
	return nil
}

// CheckStoreVersion: a version of StoreVersionPattern.
func CheckStoreVersion(v string) error {
	if !StoreVersionPattern.MatchString(v) {
		return fmt.Errorf("version %q is not dotted numbers (1.0, 2.13.1)", v)
	}
	return nil
}

// CheckFiling: a filing number of at most MaxFiling bytes.
func CheckFiling(f string) error {
	if len(f) > MaxFiling {
		return fmt.Errorf("the filing number is over %d bytes", MaxFiling)
	}
	return nil
}
