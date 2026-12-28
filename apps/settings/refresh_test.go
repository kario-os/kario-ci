package main

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/ui"
)

// onLoop is f's answer, run on the app's loop.
func onLoop[T any](p *app, f func() T) T {
	got := make(chan T)
	p.a.Post(func() { got <- f() })
	return <-got
}

// openRefreshed opens the Mobile network, accounts and VPN pages, starting
// the first two's refreshes draws times (each drawing of their rows does),
// and waits for the VPN page, which goes up with its first answer.
func openRefreshed(t *testing.T, p *app, r answerer, draws int) {
	t.Helper()
	p.a.Post(func() {
		p.pages = []string{groupPrefix + "mobile", "accounts"}
		for range draws {
			p.watchMobile()
			p.watchAccounts()
		}
		p.openVPN()
	})
	r.answer(r.next(ui.CapVPNList), ui.VPNState{})
	for end := time.Now().Add(2 * time.Second); !onLoop(p, p.vpnOpen); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the VPN page did not go up")
		}
	}
}

// refreshed waits until each of caps has been asked for, answering every
// request with an empty object.
func refreshed(t *testing.T, r answerer, caps ...string) {
	t.Helper()
	left := map[string]bool{}
	for _, c := range caps {
		left[c] = true
	}
	end := time.After(5 * time.Second)
	for len(left) > 0 {
		select {
		case m := <-r.reqs:
			delete(left, m.Cap)
			r.answer(m, struct{}{})
		case <-end:
			t.Fatalf("no refresh in 5 s: %v not asked for", slices.Sorted(maps.Keys(left)))
		}
	}
}

// Each app's open pages refresh, Mobile network, accounts and VPN, also
// after another app opened them. The refreshes were started once per
// process and bound to the first app: a test's page waited in vain for its
// refresh once another test's app had started them.
func TestPagesRefreshForEachApp(t *testing.T) {
	for i, wait := range []bool{false, true} {
		t.Run(fmt.Sprint("app", i+1), func(t *testing.T) {
			vpn, acct := vpnState, acctState
			t.Cleanup(func() { vpnState, acctState = vpn, acct })
			p, shell, reqs := fakeShell(t)
			r := answerer{t, shell, reqs}
			openRefreshed(t, p, r, 1)
			if wait {
				refreshed(t, r, ui.CapRadioState, ui.CapAccountState, ui.CapVPNList)
			}
		})
	}
}

// A page's refresh stops at the first tick after its pages closed, and
// starts again when one opens, asking once a tick however often the rows
// were drawn: nothing ticks for closed pages, and one refresh per page.
func TestPageRefreshStopsWithThePage(t *testing.T) {
	vpn, acct := vpnState, acctState
	t.Cleanup(func() { vpnState, acctState = vpn, acct })
	p, shell, reqs := fakeShell(t)
	r := answerer{t, shell, reqs}
	ticking := func() []bool {
		return onLoop(p, func() []bool { return []bool{p.mobileTick.on, p.acctTick.on, p.vpnTick.on} })
	}
	openRefreshed(t, p, r, 1)
	p.a.Post(func() { p.pages = nil })
	for end := time.Now().Add(5 * time.Second); slices.Contains(ticking(), true); time.Sleep(10 * time.Millisecond) {
		select {
		case m := <-reqs:
			t.Fatalf("%s asked for with the pages closed", m.Cap)
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("mobile, accounts, VPN still ticking 5 s after their pages closed: %v", ticking())
		}
	}
	openRefreshed(t, p, r, 3)
	refreshed(t, r, ui.CapRadioState, ui.CapAccountState, ui.CapVPNList)
	select {
	case m := <-reqs:
		t.Fatalf("%s asked for again within the tick", m.Cap)
	case <-time.After(300 * time.Millisecond):
	}
}
