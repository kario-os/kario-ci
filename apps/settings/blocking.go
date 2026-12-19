package main

import (
	"slices"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Privacy and security › Blocked numbers (32-messaging.md §6):
// the system's block list for calls and messages, and the words that send
// a message to Blocked, which Phone and the default SMS app change too.

type blockInfo struct {
	Blocking ui.BlockList `json:"blocking"`
}

func (p *app) blockingItem() ui.Node {
	n := len(p.s.Blocking.Numbers)
	return ui.Node{Kind: ui.KindItem, ID: "blocking", Title: tr.T("Blocked numbers"), Subtitle: tr.T("%d numbers · calls and messages", n),
		Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

func (p *app) blockingScreen() ui.Screen {
	b := p.s.Blocking
	s := ui.Screen{ID: "blocking", Title: tr.T("Blocked numbers"), Actions: []ui.Action{{ID: "block-add", Label: tr.T("Block a number"), Key: "a"},
		{ID: "word-add", Label: tr.T("Block a word"), Key: "w"}}, Body: []ui.Node{
		{Kind: ui.KindItem, ID: "block-hidden", Title: tr.T("Block hidden numbers"), Subtitle: tr.T("Callers who withhold their number"),
			Role: ui.RoleSwitch, Checked: b.Hidden, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}},
		{Kind: ui.KindItem, ID: "block-unknown", Title: tr.T("Block numbers not in Contacts"), Subtitle: tr.T("Short codes and named senders too"),
			Role: ui.RoleSwitch, Checked: b.Unknown, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}},
		sdk.Section(tr.T("Blocked numbers (%d)", len(b.Numbers))),
	}}
	for _, e := range b.Numbers {
		title := ui.NumberText(e)
		if pre, ok := strings.CutSuffix(e, "*"); ok {
			title = tr.T("Numbers starting with %s", pre)
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "blocked:" + e, Title: title,
			Actions: []ui.Action{{ID: "unblock", Label: tr.T("Unblock"), Primary: true}}})
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Calls from these numbers are declined without ringing and listed in Phone as blocked; their messages go to Blocked in Messages, without a notification.")))
	s.Body = append(s.Body, sdk.Section(tr.T("Blocked words (%d)", len(b.Words))))
	for _, w := range b.Words {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "word:" + w, Title: w,
			Actions: []ui.Action{{ID: "unblock-word", Label: tr.T("Unblock"), Primary: true}}})
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("A message holding one of these words goes to Blocked in Messages, whoever sent it; case, spaces and marks between the letters do not matter.")))
	return s
}

func (p *app) wordAddScreen() ui.Screen {
	return ui.Screen{ID: "word-add", Title: tr.T("Block a word"), Focus: "word", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "word", Placeholder: tr.T("A word or words"), Submit: "word-save"},
		sdk.Button("save", tr.T("Block"), "word-save"),
	}}
}

func (p *app) blockAddScreen() ui.Screen {
	return ui.Screen{ID: "block-add", Title: tr.T("Block a number"), Focus: "number", Body: []ui.Node{
		{Kind: ui.KindInput, ID: "number", Placeholder: tr.T("A number, or a prefix ending in *"), Submit: "block-save"},
		sdk.Button("save", tr.T("Block"), "block-save"),
	}}
}

// setBlock shows the change at once and sends it; the answer has the last
// word, and after a refusal the list is the system's again. kept, if any,
// runs once the system has it: the page a number or word was typed on
// stays until then.
func (p *app) setBlock(args ui.BlockSetArgs, kept func()) {
	shown := func() {
		p.a.Update(p.blockingScreen())
		p.updateMenu()
	}
	p.s.Blocking = blockChanged(p.s.Blocking, args)
	shown()
	var bl ui.BlockList
	p.a.Go(ui.CapBlockSet, args, &bl, func(err error) {
		if err != nil {
			p.notKept(err, sdk.Reason(err))
			p.a.Go(ui.CapBlockList, nil, &bl, func(err error) {
				if err == nil {
					p.s.Blocking = bl
				}
				shown()
			})
			return
		}
		p.s.Blocking = bl
		shown()
		if kept != nil {
			kept()
		}
	})
}

// leave goes back from the page id, unless the user has already.
func (p *app) leave(id string) {
	if p.a.Top() == id {
		p.a.Pop()
	}
}

// blockChanged is the list as args leave it, before the system says.
func blockChanged(b ui.BlockList, args ui.BlockSetArgs) ui.BlockList {
	if args.Hidden != nil {
		b.Hidden = *args.Hidden
	}
	if args.Unknown != nil {
		b.Unknown = *args.Unknown
	}
	edit := func(list []string, v string) []string {
		list = slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == v })
		if args.On {
			list = append(list, v)
		}
		return list
	}
	if args.Number != "" {
		b.Numbers = edit(b.Numbers, args.Number)
	}
	if args.Word != "" {
		b.Words = edit(b.Words, args.Word)
	}
	return b
}

func (p *app) blockingAction(e sdk.ActionEvent) bool {
	b := p.s.Blocking
	switch {
	case onMenu(e.Screen) && e.Node == "blocking":
		p.push(p.blockingScreen())
	case e.Screen == "blocking" && e.Action == "toggle" && e.Node == "block-hidden":
		on := !b.Hidden
		p.setBlock(ui.BlockSetArgs{Hidden: &on}, nil)
	case e.Screen == "blocking" && e.Action == "toggle" && e.Node == "block-unknown":
		on := !b.Unknown
		p.setBlock(ui.BlockSetArgs{Unknown: &on}, nil)
	case e.Screen == "blocking" && e.Action == "unblock":
		p.setBlock(ui.BlockSetArgs{Number: strings.TrimPrefix(e.Node, "blocked:")}, nil)
	case e.Screen == "blocking" && e.Action == "unblock-word":
		p.setBlock(ui.BlockSetArgs{Word: strings.TrimPrefix(e.Node, "word:")}, nil)
	case e.Action == "word-add":
		p.a.Push(p.wordAddScreen())
	case e.Action == "word-save":
		if w := strings.TrimSpace(e.Fields["word"]); w != "" {
			p.setBlock(ui.BlockSetArgs{Word: w, On: true}, func() { p.leave("word-add") })
		}
	case e.Action == "block-add":
		p.a.Push(p.blockAddScreen())
	case e.Action == "block-save":
		if n := strings.TrimSpace(e.Fields["number"]); n != "" {
			p.setBlock(ui.BlockSetArgs{Number: n, On: true}, func() { p.leave("block-add") })
		}
	default:
		return false
	}
	return true
}
