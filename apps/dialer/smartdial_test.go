package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Smart dialling listed what the digits find in the contacts' order (the
// pinyin's): after two digits the person meant could be far down, behind
// contacts whose numbers only hold the digits; a number called but not
// saved never showed, and initials with a syllable spelt out (zsan) found
// nobody. Now a name from its first syllable comes first, then from a
// later one, then a number the digits start, then one they are in; ties
// go to the contact called more often, then lately; the call log's
// numbers that are no contact's come after the contacts.
func TestSmartDialRanks(t *testing.T) {
	zhangSan := ui.Contact{ID: "c2", Name: "\u5f20\u4e09", Pinyin: "zhang san", Number: "13800000001"}
	zhangShan := ui.Contact{ID: "c3", Name: "\u5f20\u73ca", Pinyin: "zhang shan", Number: "13800000002"}
	liSi := ui.Contact{ID: "c1", Name: "\u674e\u56db", Pinyin: "li si", Number: "13897000003"}
	log := []ui.TelLogEntry{
		{Number: "13800000001", Name: zhangSan.Name, Dir: "out", Result: "outgoing", At: 20},
		{Number: "13597000004", Dir: "in", Result: "missed", At: 15},
		{Number: "13997000005", Dir: "in", Result: "blocked", At: 14},
		{Number: "13600000006", Dir: "in", Result: "answered", At: 13},
	}
	for at := range int64(5) {
		log = append(log, ui.TelLogEntry{Number: "13800000002", Name: zhangShan.Name, Dir: "out", Result: "outgoing", At: 10 - at})
	}
	f := &fakePages{answers: map[string]any{ui.CapContacts: []ui.Contact{liSi, zhangSan, zhangShan}, ui.CapTelLog: log}}
	d := newDialer(f)
	d.reload(f.Reset)
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "97"})
	want := []string{"number", "c:13800000002", "c:13800000001", "c:13897000003", "log:1"}
	if ids := bodyIDs(f.top()); !slices.Equal(ids, want) {
		t.Fatalf("typed 97: %v, want %v", ids, want)
	}
	if s := text(f.top()); s != "|"+tr.T("Contacts (%d)", 3)+"|\u5f20\u73ca|\u5f20\u4e09|\u674e\u56db|"+tr.T("Recent calls")+"|13597000004|" {
		t.Errorf("typed 97: %q", s)
	}
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "9726"})
	if ids := bodyIDs(f.top()); !slices.Equal(ids, []string{"number", "c:13800000001"}) {
		t.Fatalf("typed 9726 (zsan): %v", ids)
	}
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "1359700"})
	d.action(sdk.ActionEvent{Screen: "main", Node: "log:1", Action: "call"})
	if p := d.pending; p == nil || p.Number != "13597000004" {
		t.Fatalf("the call log's number called: %+v", p)
	}
}

// The numbers of the call log come after all the contacts found: with
// more than the page carries, the page's end shows them and brings more.
func TestSmartDialRecentAfterALongList(t *testing.T) {
	list := make([]ui.Contact, 150)
	for i := range list {
		list[i] = ui.Contact{ID: fmt.Sprintf("c%d", i+1), Name: fmt.Sprintf("Person %c%c", 'A'+i/26, 'a'+i%26), Number: fmt.Sprintf("1389700%04d", i+1)}
	}
	log := []ui.TelLogEntry{{Number: "13597000004", Dir: "in", Result: "missed", At: 1}}
	f := &fakePages{answers: map[string]any{ui.CapContacts: list, ui.CapTelLog: log}}
	d := newDialer(f)
	d.reload(f.Reset)
	d.action(sdk.ActionEvent{Screen: "main", Node: "number", Action: "changed", Value: "97"})
	ids := bodyIDs(f.top())
	if n := len(ids); n != listPage+3 || ids[1] != "c:13897000001" || ids[n-2] != "after:50" || ids[n-1] != "log:0" {
		t.Fatalf("typed 97: %d, %v ... %v", n, ids[:2], ids[n-2:])
	}
	d.viewed(sdk.ViewEvent{Screen: "main", First: ids[len(ids)-10], Last: "log:0"})
	if ids = bodyIDs(f.top()); !slices.Contains(ids, "c:13897000150") || ids[len(ids)-1] != "log:0" {
		t.Fatalf("its end shown: %v ... %v", ids[:2], ids[len(ids)-2:])
	}
}
