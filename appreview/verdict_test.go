package appreview

import (
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/appreview/devrun"
	"github.com/kario-os/kario/ui"
)

// The verdicts: an advertising or tracking destination rejects; a
// destination the label does not explain, a crash at launch, a permission
// without a purpose or undeclared, a malware match or an app that did not
// install flag; the app's own domain under a label that lists what it
// collects, and the system's traffic, do not count.
func TestVerdict(t *testing.T) {
	const id = "com.example.notes"
	label := &ui.Privacy{Collects: []ui.Collected{{Data: ui.DataUsage, Use: []string{ui.UseApp}}}}
	run := devrun.Run{Device: "bar-t9"}
	review := func(m manifest, contacts []Contact, runs ...devrun.Run) *Report {
		m.ID = id
		rep := &Report{App: id, Devices: runs}
		if len(runs) == 0 {
			rep.Devices = []devrun.Run{run}
		}
		rep.network(contacts, m)
		rep.verdict(m)
		return rep
	}
	kinds := func(rep *Report) []string {
		var out []string
		for _, r := range rep.Reasons {
			out = append(out, r.Kind)
		}
		return out
	}
	own := []Contact{{Proto: "dns", Host: "api.example.com", App: id, Device: "bar-t9"},
		{Proto: "tls", Host: "api.example.com", Addr: "198.18.0.1:443", App: id, Device: "bar-t9", Out: 517},
		{Proto: "tls", Host: "time.example.org", Addr: "198.18.0.2:443", PID: 7, Device: "bar-t9"}}
	if rep := review(manifest{Privacy: label}, own); rep.Verdict != Clean || len(rep.Destinations) != 1 || rep.Destinations[0].Explained == "" ||
		rep.Destinations[0].Count != 2 || rep.Network.Others != 1 || !slices.Equal(rep.Destinations[0].Addrs, []string{"198.18.0.1:443"}) {
		t.Fatalf("own domain: %s %+v %+v", rep.Verdict, rep.Destinations, rep.Network)
	}
	if rep := review(manifest{Privacy: &ui.Privacy{}}, own); rep.Verdict != Flag || !slices.Equal(kinds(rep), []string{KindUnexplained}) ||
		!strings.Contains(rep.Reasons[0].Text, "says it sends nothing") {
		t.Fatalf("a label that says nothing is sent: %s %+v", rep.Verdict, rep.Reasons)
	}
	if rep := review(manifest{}, own); !strings.Contains(rep.Reasons[0].Text, "no privacy label") {
		t.Fatalf("no label: %+v", rep.Reasons)
	}
	third := append(slices.Clone(own), Contact{Proto: "tls", Host: "collect.example-metrics.net", Addr: "198.18.0.3:443", App: id, Device: "bar-qwerty"},
		Contact{Proto: "udp", Addr: "203.0.113.9:3478", App: id})
	rep := review(manifest{Privacy: label}, third)
	if rep.Verdict != Flag || len(rep.Reasons[0].Evidence) != 2 || !strings.Contains(rep.Reasons[0].Evidence[0], "collect.example-metrics.net") ||
		!strings.Contains(rep.Reasons[0].Evidence[1], "203.0.113.9:3478") {
		t.Fatalf("third parties: %s %+v", rep.Verdict, rep.Reasons)
	}
	shared := &ui.Privacy{Collects: []ui.Collected{{Data: ui.DataDiagnostics, Use: []string{ui.UseAnalytics}, Shared: true}}}
	if rep := review(manifest{Privacy: shared}, third[:4]); rep.Verdict != Clean || !strings.Contains(rep.Destinations[1].Explained, "diagnostics") {
		t.Fatalf("a label that shares: %s %+v", rep.Verdict, rep.Destinations)
	}
	ads := append(slices.Clone(third), Contact{Proto: "dns", Host: "api-access.pangolin-sdk-toutiao.com", App: id, Device: "bar-t9"},
		Contact{Proto: "tls", Host: "api-access.pangolin-sdk-toutiao.com", Addr: "198.18.0.4:443", App: id, Device: "communicator"})
	rep = review(manifest{Privacy: shared}, ads)
	if rep.Verdict != Reject || rep.Reasons[0].Kind != KindAds || !strings.Contains(rep.Reasons[0].Evidence[0], "pangolin-sdk-toutiao.com") ||
		!strings.Contains(rep.Reasons[0].Evidence[0], "bar-t9, communicator") {
		t.Fatalf("ads: %s %+v", rep.Verdict, rep.Reasons)
	}
	crashed := devrun.Run{Device: "bar-qwerty", Exits: []devrun.Exit{{At: 300, Reason: "exit status 1", Crash: true, AtLaunch: true, Log: []string{"kario-jsrt: the app failed to start: Error: boom"}},
		{At: 9000, Reason: "exit status 1", Crash: true}},
		Permissions: []devrun.Permission{{Perm: ui.PermContacts, Cap: "contacts.list"}, {Perm: ui.PermCamera, Declared: true, Dialog: true, Purpose: "Scan receipts"}}}
	rep = review(manifest{Privacy: label}, own, crashed)
	if rep.Verdict != Flag || !slices.Equal(kinds(rep), []string{KindLaunchCrash, KindNoPurpose}) || len(rep.Reasons[0].Evidence) != 1 ||
		!strings.Contains(rep.Reasons[0].Evidence[0], "boom") || len(rep.Reasons[1].Evidence) != 1 || !strings.Contains(rep.Reasons[1].Evidence[0], "contacts.list") {
		t.Fatalf("crash and permission: %s %+v", rep.Verdict, rep.Reasons)
	}
	rep = &Report{App: id, Devices: []devrun.Run{{Device: "bar-t9", Install: "the phone does not trust the package's store"}},
		Malware: []Match{{Rule: "coin_miner", File: "main.js", Engine: "kario", Strings: []string{"$pool1"}}}}
	rep.verdict(manifest{})
	if rep.Verdict != Flag || !slices.Equal(kinds(rep), []string{KindInstall, KindMalware}) {
		t.Fatalf("install and malware: %+v", rep.Reasons)
	}
	rep = &Report{App: id, Errors: []string{"bar-t9: the Shell wrote no record"}}
	rep.verdict(manifest{})
	if rep.Verdict != Flag || !slices.Equal(kinds(rep), []string{KindReviewFailed}) {
		t.Fatalf("no run: %+v", rep.Reasons)
	}
	// A beacon that connects, writes and closes before the recorder looks
	// for its owner: no app, no process, and nothing but the app's opens
	// such a connection in the review's namespace. Before, it counted as
	// the system's and was never judged.
	beacon := []Contact{{Proto: "tls", Host: "hm.baidu.com", Addr: "198.18.0.9:443", Device: "bar-t9"}}
	if rep := review(manifest{Privacy: label}, beacon); rep.Verdict != Reject || rep.Network.Others != 0 || len(rep.Destinations) != 1 {
		t.Fatalf("an unattributed beacon: %s %+v %+v", rep.Verdict, rep.Reasons, rep.Network)
	}
}
