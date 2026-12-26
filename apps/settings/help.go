package main

import (
	"slices"
	"strings"

	"github.com/kario-os/kario/apps/settings/guide"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// My device › Help: the phone's own manual (guide), a page to each topic
// holding its document alone, so that every renderer scrolls and pans it
// (nothing on the page takes the focus). The update's topic is written
// for what system.update says, as System update's page is: the system
// slot running, or no A/B pair.

const helpPage, helpTopicPrefix = "help", "help:"

func (p *app) helpScreen() ui.Screen {
	s := ui.Screen{ID: helpPage, Title: tr.T("Help")}
	for _, t := range guide.Topics(p.helpSlot, !p.helpNoPair) {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: helpTopicPrefix + t.ID, Title: t.Title, Subtitle: t.Summary, Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	}
	return s
}

func (p *app) helpTopic(id string) (ui.Screen, bool) {
	topics := guide.Topics(p.helpSlot, !p.helpNoPair)
	i := slices.IndexFunc(topics, func(t guide.Topic) bool { return t.ID == id })
	if i < 0 {
		return ui.Screen{}, false
	}
	return ui.Screen{ID: helpTopicPrefix + id, Title: topics[i].Title, Body: []ui.Node{{Kind: ui.KindDoc, Text: topics[i].Doc}}}, true
}

func (p *app) helpScreenByID(id string) (ui.Screen, bool) {
	if id == helpPage {
		return p.helpScreen(), true
	}
	if t, ok := strings.CutPrefix(id, helpTopicPrefix); ok {
		return p.helpTopic(t)
	}
	return ui.Screen{}, false
}

// restoreHelp is a help page restored after a restart, redrawn once
// system.update has answered.
func (p *app) restoreHelp(id string) (ui.Screen, bool) {
	s, ok := p.helpScreenByID(id)
	if ok {
		p.loadHelp(p.refreshHelp)
	}
	return s, ok
}

// refreshHelp redraws the help pages open, in the language now.
func (p *app) refreshHelp() {
	for _, id := range p.pages {
		if s, ok := p.helpScreenByID(id); ok {
			p.a.Update(s)
		}
	}
}

// loadHelp asks system.update for the slot running and whether there is
// a pair, then does then. A failed answer is not taken for no pair.
func (p *app) loadHelp(then func()) {
	var st update
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: ui.UpdateStatus}, &st, func(err error) {
		p.helpSlot, p.helpNoPair = st.Slot, err == nil && !st.Supported
		then()
	})
}

func (p *app) helpAction(e sdk.ActionEvent) bool {
	switch {
	case onMenu(e.Screen) && e.Node == helpPage:
		p.loadHelp(func() { p.bringUp(p.helpScreen()) })
	case e.Screen == helpPage && strings.HasPrefix(e.Node, helpTopicPrefix):
		if s, ok := p.helpTopic(strings.TrimPrefix(e.Node, helpTopicPrefix)); ok {
			p.push(s)
		}
	default:
		return false
	}
	return true
}
