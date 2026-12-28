package main

import (
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The keypad's digits on a page, while its focus is in no text field (in
// one they type; 14-tui-route-and-app-framework.md §5): 1 and 7 go to the
// page's top and bottom, 2 and 8 a screen up and down, 3 and 9 zoom in and
// out, 5 lists the pages, 0 is the address bar, * reads the page in reading
// mode and # finds (while finding, the next match). A 9-key pad's menu
// shows the digits, a keyboard's the letters; the other key answers too,
// hidden.

// keypad is the phone's keys outside a text field now (ui.EnvKeypad, which
// a keyboard plugged in or paired changes: ui.EventKeypad).
var keypad = sdk.Keypad

var digits = map[string]string{
	"pagetop": "1", "pageup": "2", "zoomin": "3", "pages": "5", "pagebottom": "7", "pagedown": "8", "zoomout": "9",
	"address": "0", "reader": "*", ui.WebFindNext: "#", "find": "#",
}

// scrolls are where the page's scroll actions scroll it (web.control's
// scroll).
var scrolls = map[string]string{"pagetop": ui.ScrollTop, "pageup": ui.ScrollUp, "pagedown": ui.ScrollDown, "pagebottom": ui.ScrollBottom}

func scrollActions() []ui.Action {
	return []ui.Action{
		{ID: "pagetop", Label: tr.T("Top of the page")},
		{ID: "pageup", Label: tr.T("Up a screen")},
		{ID: "pagedown", Label: tr.T("Down a screen")},
		{ID: "pagebottom", Label: tr.T("Bottom of the page")},
	}
}

// withDigits gives the page's actions their digits, each digit to the
// first action that has it (Next before Find in page while finding).
func withDigits(acts []ui.Action) []ui.Action {
	var other []ui.Action
	taken := map[string]bool{}
	for i := range acts {
		a := &acts[i]
		d := digits[a.ID]
		if d == "" || a.Hidden || taken[d] {
			continue
		}
		taken[d] = true
		switch {
		case a.Key == "":
			a.Key = d
		case keypad() == ui.KeypadT9:
			other = append(other, ui.Action{ID: a.ID, Label: a.Label, Key: a.Key, Hidden: true})
			a.Key = d
		default:
			other = append(other, ui.Action{ID: a.ID, Label: a.Label, Key: d, Hidden: true})
		}
	}
	return append(acts, other...)
}

// startHelp is the start page's line on the browser's keys.
func startHelp() string {
	switch keypad() {
	case ui.KeypadT9:
		return tr.T("Type an address and press OK to open it; anything else is searched. On a page, 2 and 8 scroll a screen, 1 and 7 go to its top and bottom, 0 is the address bar and # finds; the left soft key lists the rest with their keys.")
	case ui.KeypadQwerty:
		return tr.T("Type an address and press OK to open it; anything else is searched. On a page, Page Down and Page Up (Fn with ↓ ↑) scroll a screen and Home and End (Fn with ← →) go to its top and bottom; the left soft key lists the rest with their keys.")
	}
	return tr.T("Type an address and press OK to open it; anything else is searched. On a page, the left soft key bookmarks, finds and zooms.")
}
