package main

import (
	"regexp"
	"strings"

	"github.com/kario-os/kario/apps/settings/guide"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// rollout is system.update's "rollout": the share of phones (percent)
// offered Version so far, and the share by which this phone is.
type rollout struct {
	Version string  `json:"version"`
	Share   float64 `json:"share"`
	Turn    float64 `json:"turn"`
}

// notesScreen shows the offered update's release notes in full, and how
// far its staged rollout has gone.
func (p *app) notesScreen() ui.Screen {
	s := ui.Screen{ID: "updnotes", Title: tr.T("Release notes")}
	if a := p.upd.Available; a != nil {
		s.Title = tr.T("What's new in %s", a.Version)
		s.Body = notesBody(a.Notes)
		if r := p.upd.Rollout; r != nil && r.Version == a.Version {
			s.Body = append(s.Body, sdk.Section(tr.T("Staged rollout")))
			s.Body = append(s.Body, rolloutBody(*r, false)...)
		}
	}
	return s
}

// notesBody is release notes as a document: Markdown, where a line of
// plain text is a paragraph of its own, as the notes written line by
// line have always read.
func notesBody(notes string) []ui.Node {
	if md := notesMarkdown(notes); md != "" {
		return []ui.Node{{Kind: ui.KindDoc, Text: md}}
	}
	return nil
}

var listItem = regexp.MustCompile(`^([-*+]|\d+[.)])\s`)

// notesMarkdown keeps fenced blocks as they are and the rows of a table
// or a list together, and makes every other line a paragraph.
func notesMarkdown(notes string) string {
	var b []string
	fence, rows := false, ""
	for _, l := range strings.Split(strings.TrimSpace(notes), "\n") {
		t := strings.TrimSpace(l)
		mark := strings.HasPrefix(t, "```")
		if fence || mark {
			if mark && !fence && rows != "" {
				b = append(b, "")
			}
			b, fence, rows = append(b, l), fence != mark, ""
			continue
		}
		if t == "" {
			continue
		}
		kind := ""
		switch {
		case strings.HasPrefix(t, "|"):
			kind = "table"
		case listItem.MatchString(t):
			kind = "list"
		}
		if rows != "" && rows != kind {
			b = append(b, "")
		}
		if kind == "" {
			b = append(b, t, "")
		} else {
			b = append(b, strings.TrimRight(l, " \t"))
		}
		rows = kind
	}
	return strings.TrimSpace(strings.Join(b, "\n"))
}

// notesHeadline is the notes' first line of text, for the offer's row.
func notesHeadline(notes string) string {
	fence := false
	for _, l := range strings.Split(notes, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			fence = !fence
			continue
		}
		if t = strings.TrimSpace(strings.TrimLeft(t, "#")); !fence && t != "" {
			return t
		}
	}
	return ""
}

// rolloutBody explains a staged rollout and draws it: the share of phones
// offered the version now, this phone's turn, and every phone.
func rolloutBody(r rollout, held bool) []ui.Node {
	where := tr.T("%g%% of phones have been offered %s so far, this phone among them.", r.Share, r.Version)
	if held {
		where = tr.T("%g%% of phones have been offered %s so far. This phone's turn comes by %g%%: it checks by itself, or press Check for updates.", r.Share, r.Version, r.Turn)
	}
	md := tr.T("A new version goes out to a share of phones at a time, so that a problem found early reaches few of them. Each phone draws its place in the queue once, and keeps it to itself.") +
		"\n\n" + where + "\n\n" + guide.RolloutTimeline(r.Version, r.Share, r.Turn)
	return []ui.Node{{Kind: ui.KindDoc, Text: md}}
}

// rolloutScreen is System update › Staged rollout, while the version on
// the server waits for this phone's turn.
func (p *app) rolloutScreen() ui.Screen {
	s := ui.Screen{ID: "rollout", Title: tr.T("Staged rollout")}
	if r := p.upd.Rollout; r != nil {
		s.Body = rolloutBody(*r, p.upd.Available == nil)
	}
	return s
}

// openUpdate shows System update as the system has it now.
func (p *app) openUpdate() {
	p.a.Go(ui.CapSystemUpdate, ui.UpdateArgs{Action: ui.UpdateStatus}, &p.upd, func(err error) {
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		}
		p.updatePage, p.updRestarted = true, false
		p.bringUp(p.updateScreen())
	})
}
