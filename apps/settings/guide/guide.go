// Package guide is the built-in documents Settings shows: the help's
// topics, and the diagrams drawn from what the system measures (the
// battery today, what takes the storage, a staged rollout). Each is
// Markdown for a doc node. Every diagram fits the narrowest document, 32
// columns on bar-t9, in every language (shell's TestBuiltinDiagramsFit):
// a sequence has three participants at most, a pie's labels five columns.
package guide

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A Topic is a page of the help.
type Topic struct {
	ID, Title, Summary, Doc string
}

// Topics are the help's pages, the keys first. pair: the phone has an A/B
// pair of systems (system.update's supported); slot is the one it runs
// ("a" or "b"; "" not known), which the update's page names. Without a
// pair the update's page says how the system is replaced instead.
func Topics(slot string, pair bool) []Topic {
	update := Topic{"update", tr.T("A system update"), tr.T("Two systems, and the way back"), updateDoc(slot)}
	if !pair {
		update.Summary, update.Doc = tr.T("No online update: flashed from a computer"), flashDoc()
	}
	return []Topic{
		{"keys", tr.T("The keys"), tr.T("What each key does"), keysDoc()},
		{"call", tr.T("A phone call"), tr.T("Answer, hold, swap calls, hang up"), callDoc()},
		{"pay", tr.T("Paying by scanning"), tr.T("Who sees what when you pay"), payDoc()},
		{"messages", tr.T("Hongyan's messages"), tr.T("How they are locked on the way"), messagesDoc()},
		update,
	}
}

func diagram(lines ...string) string {
	return "```mermaid\n" + strings.Join(lines, "\n") + "\n```"
}

func doc(blocks ...string) string { return strings.Join(blocks, "\n\n") }

func bullets(items ...string) string { return "- " + strings.Join(items, "\n- ") }

func steps(items ...string) string {
	for i := range items {
		items[i] = fmt.Sprintf("%d. %s", i+1, items[i])
	}
	return strings.Join(items, "\n")
}

func keysDoc() string {
	return doc(
		tr.T("Everything on the phone works with its keys. The labels at the bottom of the screen say what the soft keys do on the page you are on."),
		diagram("mindmap",
			"  root(("+tr.T("Keys")+"))",
			"    "+tr.T("OK"),
			"      "+tr.T("Do what is focused"),
			"    "+tr.T("Left soft key"),
			"      "+tr.T("Options of the page"),
			"    "+tr.T("Right soft key"),
			"      "+tr.T("The page's main task"),
			"    "+tr.T("Back"),
			"      "+tr.T("One step back"),
			"    "+tr.T("Call key"),
			"      "+tr.T("Dial, answer"),
			"    "+tr.T("End key"),
			"      "+tr.T("Hang up, idle screen"),
			"    "+tr.T("Keys 1 to 9"),
			"      "+tr.T("Open apps on the menu"),
			"    "+tr.T("Typing"),
			"      "+tr.T("Jump to an item"),
		),
		bullets(
			tr.T("Options lists everything the page and the focused item can do, with each one's shortcut beside it."),
			tr.T("Holding OK opens the menu of the focused item, as a long press does on a touchscreen."),
			tr.T("Back keeps your place: a list stays where it was, and half-written text stays."),
			tr.T("Outside a text field, typing a letter jumps to the next item starting with it; on the idle screen, digits and the call key make a call."),
		),
	)
}

func callDoc() string {
	return doc(
		tr.T("A call goes through these states; the keys below move it from one to the next."),
		diagram("stateDiagram-v2",
			`  state "`+tr.T("Ringing")+`" as Ringing`,
			`  state "`+tr.T("Talking")+`" as Talking`,
			`  state "`+tr.T("On hold")+`" as Held`,
			`  state "`+tr.T("Ended")+`" as Ended`,
			"  [*] --> Ringing",
			"  Ringing --> Talking: "+tr.T("Answer"),
			"  Talking --> Held: "+tr.T("Hold"),
			"  Held --> Talking: "+tr.T("Resume"),
			"  Talking --> Ended: "+tr.T("Hang up"),
		),
		bullets(
			tr.T("Ringing: OK or the call key answers; the end key declines."),
			tr.T("Talking: Options › Hold puts the other person on hold, and Resume call brings them back. With a second call, Swap calls changes which one you talk to."),
			tr.T("The end key hangs up. Back only leaves the call screen: the call goes on, and the call key brings the screen back."),
		),
	)
}

func payDoc() string {
	return doc(
		tr.T("Paying a shop by scanning its code with Feiqian goes like this:"),
		diagram("sequenceDiagram",
			"  participant F as "+tr.T("Feiqian"),
			"  participant K as "+tr.T("System"),
			"  participant S as "+tr.T("Shop"),
			"  F->>K: "+tr.T("Scan"),
			"  K-->>F: "+tr.T("The code"),
			"  F->>K: "+tr.T("Confirm"),
			"  Note over K: "+tr.T("Secure page"),
			"  K-->>F: "+tr.T("Signed"),
			"  F->>S: "+tr.T("Pay"),
			"  S-->>F: "+tr.T("Result"),
		),
		steps(
			tr.T("Feiqian asks the system to scan. The camera is the system's: Feiqian gets only the text in the code, never the picture."),
			tr.T("Before paying, Feiqian asks for the system's secure confirmation: a page the system draws itself, showing the shop and the amount. Check them, then enter your payment PIN or use your fingerprint."),
			tr.T("The system signs exactly what that page showed, with a key that never leaves this phone. Feiqian gets the signature, never your PIN or fingerprint."),
			tr.T("Feiqian's server checks the signature and pays the shop; the result comes back to Feiqian."),
		),
		tr.T("If the shop or the amount on the secure page is wrong, press Back: nothing is paid."),
	)
}

func messagesDoc() string {
	return doc(
		tr.T("Hongyan's messages reach this phone locked with a key only this phone holds:"),
		diagram("sequenceDiagram",
			"  participant S as "+tr.T("Hongyan"),
			"  participant G as "+tr.T("Push"),
			"  participant P as "+tr.T("Phone"),
			"  P->>S: "+tr.T("Public key"),
			"  S->>G: "+tr.T("Locked"),
			"  G->>P: "+tr.T("Locked"),
			"  Note over P: "+tr.T("Opened"),
		),
		steps(
			tr.T("When Hongyan signs in, it gives its server this phone's public key. The private key is made and kept by the system's key service: Hongyan itself never holds it."),
			tr.T("Hongyan's server locks each message with that key. The push relay and the system only pass the locked message on and cannot read it."),
			tr.T("On the phone, Hongyan asks the key service to open it. A message changed on the way does not open, and no other app's key opens it."),
		),
		tr.T("A notification's title and text are shown by the system, so they are not locked: Hongyan can put only \"New message\" there and keep the words in the locked part."),
	)
}

func updateDoc(slot string) string {
	cur, other := "A", "B"
	if strings.EqualFold(slot, "b") {
		cur, other = "B", "A"
	}
	intro := tr.T("The phone has two copies of the system, A and B, and runs one of them.")
	if slot != "" {
		intro = tr.T("The phone has two copies of the system, A and B; it is running %s now.", cur)
	}
	return doc(intro,
		diagram("sequenceDiagram",
			"  participant S as "+tr.T("Server"),
			"  participant C as "+cur,
			"  participant O as "+other,
			"  S->>C: "+tr.T("Update"),
			"  C->>O: "+tr.T("Write"),
			"  C->>O: "+tr.T("Restart"),
			"  alt "+tr.T("Starts"),
			"    Note over O: "+tr.T("Kept"),
			"  else "+tr.T("Fails"),
			"    O->>C: "+tr.T("Back to %s", cur),
			"  end",
		),
		steps(
			tr.T("The update downloads while you use the phone and is written into the other copy, %s. The copy running, %s, is not touched.", other, cur),
			tr.T("The new system takes over after a restart: the phone starts from %s.", other),
			tr.T("If %s starts and works, the phone keeps it; the next update goes into %s.", other, cur),
			tr.T("If %s does not start properly, the phone goes back to %s by itself, as it was before, and System update says so.", other, cur),
		),
		tr.T("Contacts, messages, photos and apps' data are kept apart from both copies: an update, or going back, leaves them as they are."),
	)
}

// flashDoc is the update's page on a phone without a pair. It opens with
// the words System update says there (Settings' catalog has the same
// message).
func flashDoc() string {
	return doc(
		tr.T("This device cannot update online: it has no A/B pair of system partitions."),
		tr.T("A new system is flashed onto the phone from a computer, over the USB cable. Flashing erases everything on the phone: contacts, messages, photos and apps' data go with it."),
		tr.T("To keep them, back the phone up first in My device › Backup and restore and copy the backup to the computer; after flashing, copy it back and restore it there."),
	)
}

// The battery's states in a day (Settings › Battery › Today).
const (
	ScreenOn = "screen"
	Awake    = "awake"
	Asleep   = "asleep"
	Charging = "charging"
)

// BatteryStates are the states, in the order shown.
var BatteryStates = []string{ScreenOn, Awake, Asleep, Charging}

// BatteryLabel is a state's label on the pie (five columns at most) and
// what it means.
func BatteryLabel(state string) (short, long string) {
	switch state {
	case ScreenOn:
		return tr.T("Use"), tr.T("The screen on")
	case Awake:
		return tr.T("Awake"), tr.T("The screen off, the phone awake: apps and the network at work")
	case Asleep:
		return tr.T("Sleep"), tr.T("The phone asleep, using the least")
	case Charging:
		return tr.T("Plug"), tr.T("On the charger")
	}
	return state, ""
}

// BatteryPie is the day's minutes by state; "" with under a minute in all.
func BatteryPie(minutes map[string]int) string {
	lines, total := []string{"pie title " + tr.T("Today")}, 0
	for _, s := range BatteryStates {
		if m := minutes[s]; m > 0 {
			short, _ := BatteryLabel(s)
			lines, total = append(lines, fmt.Sprintf(`  "%s" : %d`, short, m)), total+m
		}
	}
	if total == 0 {
		return ""
	}
	return diagram(lines...)
}

// A Plug is the charger plugged in (In) or out at At, in the zone shown,
// with the level then (Pct, -1 not known).
type Plug struct {
	At  time.Time
	In  bool
	Pct int
}

// ChargerTimeline is the day's comings and goings of the charger; "" for
// none.
func ChargerTimeline(plugs []Plug) string {
	if len(plugs) == 0 {
		return ""
	}
	lines := []string{"timeline", "  title " + tr.T("Charger")}
	for _, p := range plugs {
		what := tr.T("Unplugged")
		if p.In {
			what = tr.T("Plugged in")
		}
		if p.Pct >= 0 {
			what = tr.T("%s at %d%%", what, p.Pct)
		}
		lines = append(lines, "  "+ClockTime(p.At)+" : "+what)
	}
	return diagram(lines...)
}

// ClockTime is a time of day without a colon: a timeline's colon
// separates its events, and a semicolon its statements (so no entity).
func ClockTime(t time.Time) string { return tr.T("%d.%02d", t.Hour(), t.Minute()) }

// What the data partition holds, by the kinds the Shell counts
// (shell/storage.go's storageOf), in the order shown.
var StorageKinds = []string{"apps", "media", "files", "messages", "caches", "system"}

// StorageLabel is a kind's label on the pie, five columns at most.
func StorageLabel(kind string) string {
	switch kind {
	case "apps":
		return tr.T("Apps")
	case "media":
		return tr.T("Media")
	case "files":
		return tr.T("Files")
	case "messages":
		return tr.T("SMS")
	case "caches":
		return tr.T("Cache")
	case "system":
		return tr.T("OS")
	}
	return kind
}

// StoragePie is the bytes each kind takes; "" with nothing counted.
func StoragePie(bytes map[string]uint64) string {
	lines, counted := []string{"pie title " + tr.T("What takes the space")}, false
	for _, k := range StorageKinds {
		if b := bytes[k]; b > 0 {
			lines, counted = append(lines, fmt.Sprintf(`  "%s" : %d`, StorageLabel(k), b)), true
		}
	}
	if !counted {
		return ""
	}
	return diagram(lines...)
}

// RolloutTimeline is a version going out in stages: share is the percent
// of phones offered it so far, turn the percent this phone's turn comes
// at.
func RolloutTimeline(version string, share, turn float64) string {
	type stage struct {
		at   float64
		what string
		// mine: this phone's turn, listed before "now" at the same share.
		mine bool
	}
	stages := []stage{{share, tr.T("Now"), false}, {turn, tr.T("This phone"), true}}
	if turn < 100 {
		stages = append(stages, stage{100, tr.T("Every phone"), false})
	}
	slices.SortStableFunc(stages, func(a, b stage) int {
		switch {
		case a.at != b.at:
			return cmp.Compare(a.at, b.at)
		case a.mine:
			return -1
		case b.mine:
			return 1
		}
		return 0
	})
	lines := []string{"timeline", "  title " + tr.T("Rollout of %s", version)}
	for _, s := range stages {
		lines = append(lines, fmt.Sprintf("  %g%% : %s", s.at, s.what))
	}
	return diagram(lines...)
}
