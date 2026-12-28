package sdk

import (
	"slices"
	"strings"

	"github.com/kario-os/kario/ui"
)

func dataName(d string) string {
	switch d {
	case ui.DataAccount:
		return tr.T("Name, phone number and email")
	case ui.DataContacts:
		return tr.T("Contacts")
	case ui.DataLocation:
		return tr.T("Location")
	case ui.DataPhotos:
		return tr.T("Photos and videos")
	case ui.DataAudio:
		return tr.T("Audio recordings")
	case ui.DataMessages:
		return tr.T("Messages")
	case ui.DataPayment:
		return tr.T("Payment and card details")
	case ui.DataIdentifiers:
		return tr.T("Identifiers")
	case ui.DataUsage:
		return tr.T("Usage data")
	case ui.DataDiagnostics:
		return tr.T("Diagnostics")
	}
	return d
}

func useName(u string) string {
	switch u {
	case ui.UseApp:
		return tr.T("app features")
	case ui.UseAnalytics:
		return tr.T("analytics")
	case ui.UseAds:
		return tr.T("advertising")
	}
	return u
}

// PrivacyNodes are an app's privacy label (33-app-guidelines.md §3), as the
// store's Details page and the app's page in Settings show it: what the
// system knows (an app without network access sends nothing; a part of the
// system without it has the system's services send for it), else what the
// developer declares, closed by declared, which says who stands for it.
func PrivacyNodes(permissions []string, p *ui.Privacy, declared string) []ui.Node {
	out := []ui.Node{Section(tr.T("Privacy"))}
	net := slices.Contains(permissions, ui.PermNet)
	switch {
	case !net && slices.Contains(permissions, ui.PermSystem):
		return append(out, Styled(ui.StyleDim, tr.T("Part of the system, without network access of its own: what the system's services send for it is not listed here")))
	case !net:
		return append(out, Styled(ui.StyleOK, tr.T("No data leaves the phone: the app has no network access (checked by the system)")))
	case p == nil:
		return append(out, Styled(ui.StyleDim, tr.T("The developer has not provided privacy details")))
	case len(p.Collects) == 0:
		out = append(out, ui.Node{Kind: ui.KindText, Text: tr.T("Collects no data")})
	}
	for _, d := range ui.PrivacyData {
		i := slices.IndexFunc(p.Collects, func(c ui.Collected) bool { return c.Data == d })
		if i < 0 {
			continue
		}
		c := p.Collects[i]
		var how []string
		for _, u := range c.Use {
			how = append(how, useName(u))
		}
		if c.Linked {
			how = append(how, tr.T("linked to you"))
		}
		if c.Shared {
			how = append(how, tr.T("shared with third parties"))
		}
		out = append(out, ui.Node{Kind: ui.KindText, Text: tr.T("Sent: %s (%s)", dataName(d), strings.Join(how, tr.T(", ")))})
	}
	var local []string
	for _, d := range ui.PrivacyData {
		if slices.Contains(p.Local, d) {
			local = append(local, dataName(d))
		}
	}
	if len(local) > 0 {
		out = append(out, ui.Node{Kind: ui.KindText, Text: tr.T("Used on this phone only: %s", strings.Join(local, tr.T(", ")))})
	}
	return append(out, Styled(ui.StyleDim, declared))
}
