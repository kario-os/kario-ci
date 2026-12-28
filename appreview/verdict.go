package appreview

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/kario-os/kario/adscan"
	"github.com/kario-os/kario/ui"
)

// What a report keeps of the network's contacts and destinations.
const (
	maxReportContacts = 500
	maxAddrs          = 5
	maxEvidence       = 10
)

// network puts the app's contacts together by destination and keeps
// them in the report. Those no process could be found for (a socket
// closed before the recorder looked for its owner) count as the app's:
// the system's long-lived services are found, and nothing but the Shell,
// its services and the app runs in the review's namespace.
func (rep *Report) network(contacts []Contact, m manifest) {
	list := adscan.Default().List()
	byKey := map[string]int{}
	for _, c := range contacts {
		if c.App != rep.App && (c.App != "" || c.PID != 0) {
			rep.Network.Others++
			continue
		}
		if len(rep.Network.Contacts) < maxReportContacts {
			rep.Network.Contacts = append(rep.Network.Contacts, c)
		}
		key := c.Host
		if key == "" {
			key = hostOf(c.Addr)
		}
		i, ok := byKey[key]
		if !ok {
			i = len(rep.Destinations)
			byKey[key] = i
			d := Destination{Host: c.Host, First: c.At}
			if c.Host != "" {
				if e, match, ok := list.Host(c.Host); ok {
					d.List, d.Kind, d.Match = e.Name, e.Kind, match
				}
			}
			d.Explained = explain(c.Host, m)
			rep.Destinations = append(rep.Destinations, d)
		}
		d := &rep.Destinations[i]
		d.Count++
		d.Out += c.Out
		d.In += c.In
		d.Protos = uniqueAdd(d.Protos, c.Proto)
		d.Devices = uniqueAdd(d.Devices, c.Device)
		if c.Proto != "dns" && len(d.Addrs) < maxAddrs {
			d.Addrs = uniqueAdd(d.Addrs, firstNonEmpty(c.Upstream, c.Addr))
		}
	}
}

func hostOf(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// firstParty is the domain an app ID names (com.example.notes:
// example.com), empty when it names none.
func firstParty(id string) string {
	f := strings.Split(strings.ToLower(id), ".")
	if len(f) < 2 {
		return ""
	}
	return f[1] + "." + f[0]
}

// explain says how the privacy label accounts for data going to host:
// to the app's own domain when it lists data it collects, to others when
// it says some of that is shared with third parties. An address without
// a name, and anything when the label says the app sends nothing (or it
// has none), is not accounted for.
func explain(host string, m manifest) string {
	if host == "" {
		return ""
	}
	p := m.Privacy
	if p == nil || len(p.Collects) == 0 {
		return ""
	}
	var shared []string
	for _, c := range p.Collects {
		if c.Shared {
			shared = append(shared, c.Data)
		}
	}
	if fp := firstParty(m.ID); fp != "" && (host == fp || strings.HasSuffix(host, "."+fp)) {
		return fmt.Sprintf("the app's own domain (%s), and the label lists the data it collects", fp)
	}
	if len(shared) > 0 {
		return "the label says " + strings.Join(shared, ", ") + " goes to third parties"
	}
	return ""
}

// verdict decides: an advertising or tracking destination rejects; a
// destination the label does not explain, a crash at launch, a
// permission asked for without a purpose, a malware rule's match, an app
// that did not install or a review that did not run flag the submission
// for a reviewer; otherwise it is clean.
func (rep *Report) verdict(m manifest) {
	add := func(v, kind, text string, ev []string) {
		if len(ev) > maxEvidence {
			ev = append(ev[:maxEvidence], fmt.Sprintf("and %d more", len(ev)-maxEvidence))
		}
		rep.Reasons = append(rep.Reasons, Reason{Verdict: v, Kind: kind, Text: text, Evidence: ev})
	}
	for _, kind := range []string{adscan.KindAds, adscan.KindTracking} {
		var ev []string
		for _, d := range rep.Destinations {
			if d.Kind == kind {
				ev = append(ev, fmt.Sprintf("%s: %s (%s, matching %s) over %s on %s, first at %d ms", rep.App, d.Host, d.List, d.Match,
					strings.Join(d.Protos, ", "), strings.Join(d.Devices, ", "), d.First))
			}
		}
		if len(ev) > 0 {
			what := map[string]string{adscan.KindAds: "contacted a third-party advertising service", adscan.KindTracking: "contacted a tracking service"}[kind]
			add(Reject, map[string]string{adscan.KindAds: KindAds, adscan.KindTracking: KindTracking}[kind],
				"the app "+what+", which Kario does not allow ("+adscan.Section+")", ev)
		}
	}
	var unexplained []string
	for _, d := range rep.Destinations {
		if d.Kind == "" && d.Explained == "" {
			unexplained = append(unexplained, fmt.Sprintf("%s over %s on %s (%d times, %d bytes out)", firstNonEmpty(d.Host, strings.Join(d.Addrs, " ")),
				strings.Join(d.Protos, ", "), strings.Join(d.Devices, ", "), d.Count, d.Out))
		}
	}
	if len(unexplained) > 0 {
		label := "its privacy label does not account for them"
		switch {
		case m.Privacy == nil:
			label = "it has no privacy label"
		case len(m.Privacy.Collects) == 0:
			label = "its privacy label says it sends nothing"
		}
		add(Flag, KindUnexplained, "the app sent data to destinations, and "+label+" (33-app-guidelines.md §3)", unexplained)
	}
	var crashes, perms, installs []string
	for _, run := range rep.Devices {
		if run.Install != "" {
			installs = append(installs, run.Device+": "+run.Install)
		}
		for _, e := range run.Exits {
			if e.Crash && e.AtLaunch {
				ev := fmt.Sprintf("%s: %s at %d ms", run.Device, e.Reason, e.At)
				if len(e.Log) > 0 {
					ev += ": " + e.Log[len(e.Log)-1]
				}
				crashes = append(crashes, ev)
			}
		}
		for _, p := range run.Permissions {
			switch {
			case !p.Declared:
				perms = append(perms, fmt.Sprintf("%s: %s asked for through %s, not declared in the manifest", run.Device, p.Perm, p.Cap))
			case p.Dialog && p.Purpose == "" && ui.RuntimePerms[p.Perm] != "":
				perms = append(perms, fmt.Sprintf("%s: %s asked for without a purpose", run.Device, p.Perm))
			}
		}
	}
	if len(installs) > 0 {
		add(Flag, KindInstall, "the app did not install in the Shell", installs)
	}
	if len(crashes) > 0 {
		add(Flag, KindLaunchCrash, "the app crashed as it started", crashes)
	}
	if len(perms) > 0 {
		add(Flag, KindNoPurpose, "the app asked for permissions without saying what for", slices.Compact(perms))
	}
	if len(rep.Malware) > 0 {
		var ev []string
		for _, mt := range rep.Malware {
			ev = append(ev, fmt.Sprintf("%s: %s (%s) %s", mt.File, mt.Rule, mt.Engine, strings.Join(mt.Strings, " ")))
		}
		add(Flag, KindMalware, "the app's files match malware rules", ev)
	}
	if len(rep.Devices) == 0 {
		add(Flag, KindReviewFailed, "the review could not drive the app", rep.Errors)
	}
	rep.Verdict = Clean
	for _, r := range rep.Reasons {
		if r.Verdict == Reject {
			rep.Verdict = Reject
			break
		}
		rep.Verdict = Flag
	}
}
