package main

import (
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// notesScreen shows the offered update's release notes in full.
func (p *app) notesScreen() ui.Screen {
	s := ui.Screen{ID: "updnotes", Title: tr.T("Release notes")}
	if a := p.upd.Available; a != nil {
		s.Title = tr.T("What's new in %s", a.Version)
		s.Body = notesBody(a.Notes)
	}
	return s
}

// notesBody is release notes as text, a paragraph to each line.
func notesBody(notes string) []ui.Node {
	var out []ui.Node
	for _, l := range strings.Split(strings.TrimSpace(notes), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, ui.Node{Kind: ui.KindText, Text: l})
		}
	}
	return out
}

// openUpdate shows System update as the system has it now.
func (p *app) openUpdate() {
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: ui.UpdateStatus}, &p.upd, func(err error) {
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		}
		p.updatePage = true
		p.bringUp(p.updateScreen())
	})
}
