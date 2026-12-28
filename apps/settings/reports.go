package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › More settings › Developer options › Problem reports, and the
// page of one (docs/40-testing.md §13): what the system kept when an app,
// the system or its renderer crashed or stopped responding. The system's
// notification of new reports opens the list, with or without developer
// mode. Saving puts a report into Files, which a computer the user trusts
// gets over USB; sharing goes through the share sheet. Nothing is sent by
// the system.

type reportInfo struct {
	ID         int64     `json:"id"`
	Title      string    `json:"title"`
	Time       time.Time `json:"time"`
	Last       time.Time `json:"last"`
	Count      int       `json:"count"`
	AppVersion string    `json:"app_version"`
	System     string    `json:"system"`
	Reason     string    `json:"reason"`
	Log        []string  `json:"log"`
}

type reportsInfo struct {
	// Reports: newest first.
	Reports []reportInfo `json:"reports"`
}

const reportPage = "report:"

func shownTime(t time.Time) string { return t.In(sdk.Zone()).Format("01-02 15:04") }

func (p *app) reportsItem() ui.Node {
	sub := tr.T("None")
	if n := len(p.s.Reports); n > 0 {
		sub = tr.T("%d kept, the newest %s", n, shownTime(p.s.Reports[0].Time))
	}
	return ui.Node{Kind: ui.KindItem, ID: "reports", Title: tr.T("Problem reports"), Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

func (p *app) reportsScreen() ui.Screen {
	s := ui.Screen{ID: "reports", Title: tr.T("Problem reports")}
	for _, r := range p.s.Reports {
		trailing := shownTime(r.Time)
		if r.Count > 1 {
			trailing = tr.T("%d times", r.Count)
		}
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: reportPage + strconv.FormatInt(r.ID, 10), Title: r.Title, Subtitle: r.Reason,
			Trailing: trailing, Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	}
	if len(s.Body) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No reports")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Kept when an app or the system crashes or stops responding, the newest ones. Nothing is sent: save one to Files or share it to pass it on.")))
	return s
}

func (p *app) report(id int64) (reportInfo, bool) {
	for _, r := range p.s.Reports {
		if r.ID == id {
			return r, true
		}
	}
	return reportInfo{}, false
}

func (p *app) reportScreen(id int64) ui.Screen {
	s := ui.Screen{ID: reportPage + strconv.FormatInt(id, 10), Title: tr.T("Problem report")}
	r, ok := p.report(id)
	if !ok {
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("This report is gone"))}
		return s
	}
	s.Title = r.Title
	s.Actions = []ui.Action{{ID: ui.SettingReportSave, Label: tr.T("Save to Files"), Key: "u"},
		{ID: ui.SettingReportShare, Label: tr.T("Share"), Key: "s"}, {ID: ui.SettingReportDelete, Label: tr.T("Delete"), Key: "d"}}
	when := r.Time.In(sdk.Zone()).Format("2006-01-02 15:04:05")
	if r.Count > 1 {
		when = tr.T("%s, %d times, the last at %s", when, r.Count, shownTime(r.Last))
	}
	s.Body = []ui.Node{
		{Kind: ui.KindText, Text: tr.T("When: %s", when)},
		{Kind: ui.KindText, Text: tr.T("System: %s", r.System)},
	}
	if r.AppVersion != "" {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Text: tr.T("App version: %s", r.AppVersion)})
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindText, Text: tr.T("Reason: %s", r.Reason)})
	if len(r.Log) > 0 {
		s.Body = append(s.Body, sdk.Section(tr.T("Log")), sdk.Styled(ui.StyleDim, strings.Join(r.Log, "\n")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Numbers, addresses, links and quoted text are taken out of the log, and of an app's own log only the lines that say where in its code it was are kept.")))
	return s
}

func (p *app) reportsScreenByID(id string) (ui.Screen, bool) {
	if id == "reports" {
		return p.reportsScreen(), true
	}
	if v, ok := strings.CutPrefix(id, reportPage); ok {
		n, err := strconv.ParseInt(v, 10, 64)
		return p.reportScreen(n), err == nil
	}
	return ui.Screen{}, false
}

// reportsAction handles the reports' pages; false for the rest.
func (p *app) reportsAction(e sdk.ActionEvent) bool {
	switch {
	case e.Node == "reports" && (e.Screen == "devoptions" || onMenu(e.Screen)):
		p.push(p.reportsScreen())
	case e.Screen == "reports" && strings.HasPrefix(e.Node, reportPage):
		s, ok := p.reportsScreenByID(e.Node)
		if ok {
			p.push(s)
		}
	case strings.HasPrefix(e.Screen, reportPage) && (e.Action == ui.SettingReportSave || e.Action == ui.SettingReportShare || e.Action == ui.SettingReportDelete):
		id, err := strconv.ParseInt(strings.TrimPrefix(e.Screen, reportPage), 10, 64)
		if err != nil {
			return true
		}
		p.set(e.Action, float64(id))
		if e.Action == ui.SettingReportDelete {
			p.a.Pop()
		}
	default:
		return false
	}
	return true
}

// refreshReports shows the reports again on their open pages.
func (p *app) refreshReports() {
	p.a.Update(p.reportsScreen())
	for _, id := range p.pages {
		if strings.HasPrefix(id, reportPage) {
			if s, ok := p.reportsScreenByID(id); ok {
				p.a.Update(s)
			}
		}
	}
}
