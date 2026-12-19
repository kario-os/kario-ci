package shell

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// setupNetsShownNow are the Wi-Fi step's network rows as "SSID bars
// secured subtitle".
func setupNetsShownNow(c *Core) []string {
	var got []string
	for _, n := range c.sys.top().S.Body {
		if strings.HasPrefix(n.ID, setupNetPrefix) && n.Wifi != nil {
			got = append(got, fmt.Sprintf("%s %d %v %s", n.Title, n.Wifi.Bars, n.Wifi.Secured, n.Subtitle))
		}
	}
	return got
}

// The setup wizard's Wi-Fi step lists the networks in range (report 017
// §9.5: it said only whether the phone was on one): the one the phone is
// on first, then the strongest, each with its signal and whether it is
// secured, worded as Settings' rows; a network picked opens Settings'
// Wi-Fi page alone joining it, the one the phone is on that page.
func TestSetupWifiListsNetworks(t *testing.T) {
	lt, apps := setupCore(t, "")
	c := lt.c
	c.loadSetup(true)
	c.Key(Named(KeyF2))
	c.Key(Named(KeyF2))
	atScreen(t, c, "sys.setup:wifi")
	want := []string{
		"Kario-Office 4 true " + tr.T("Secured"),
		"Kario-Guest 3 false " + tr.T("Unsecured"),
		"CMCC-8F2A 1 true " + tr.T("Secured"),
	}
	lt.pump("the networks in range", func() bool { return slices.Equal(setupNetsShownNow(c), want) })
	if _, ok := rowOf(c, "wifi-pick"); !ok {
		t.Fatal("no row for Settings' Wi-Fi under the networks")
	}

	if err := c.wifi.connect("Kario-Guest", ui.WifiArgs{SSID: "Kario-Guest"}); err != nil {
		t.Fatal(err)
	}
	c.setupNetChanged()
	joined := []string{"Kario-Guest 3 false " + tr.T("Connected"), want[0], want[2]}
	lt.pump("the network joined first", func() bool { return slices.Equal(setupNetsShownNow(c), joined) })

	settings := apps[appSettings]
	opened := func() []string {
		var got []string
		for {
			select {
			case o := <-settings.out:
				if o.m.T == ui.MsgEvent && o.m.Event == ui.EventOpen {
					got = append(got, o.m.Value)
				}
			default:
				return got
			}
		}
	}
	opened()
	for range 10 {
		if c.sys.top().focus != setupNetPrefix+"CMCC-8F2A" {
			c.Key(Named(KeyUp))
		}
	}
	c.Key(Named(KeyEnter))
	if got := opened(); c.fg != settings || !slices.Equal(got, []string{ui.LinkSettingsPage + "wifi:CMCC-8F2A"}) {
		t.Fatalf("in front %v, Settings opened at %q", c.fg, got)
	}
	c.backOut()
	atScreen(t, c, "sys.setup:wifi")
	for range 10 {
		if c.sys.top().focus != setupNetPrefix+"Kario-Guest" {
			c.Key(Named(KeyUp))
		}
	}
	c.Key(Named(KeyEnter))
	if got := opened(); c.fg != settings || !slices.Equal(got, []string{ui.LinkSettingsPage + "wifi"}) {
		t.Fatalf("in front %v, Settings opened at %q for the network joined", c.fg, got)
	}
}

// The step lists the strongest setupNetsShown networks, the one the phone
// is on among them however weak, and none without a name.
func TestSetupNetsKeepsTheStrongest(t *testing.T) {
	var all []ui.WifiNet
	for i := range setupNetsShown + 3 {
		all = append(all, ui.WifiNet{SSID: fmt.Sprintf("n%d", i), Signal: i % 5})
	}
	all = append(all, ui.WifiNet{SSID: "", Signal: 4}, ui.WifiNet{SSID: "home", Signal: 0, Connected: true})
	got := setupNets(all)
	if len(got) != setupNetsShown || got[0].SSID != "home" {
		t.Fatalf("%d networks, the first %q", len(got), got[0].SSID)
	}
	for i, n := range got[1:] {
		if n.SSID == "" || i > 0 && n.Signal > got[i].Signal {
			t.Fatalf("not strongest first: %+v", got)
		}
	}
}

// A network row's signal goes to a renderer that draws the fan ("wifi") as
// the item's wifi, its bars kept to 0-4; any other renderer, and the text
// screen, gets the bars as trailing text, the app's own trailing text
// kept.
func TestWifiRowIconOrBars(t *testing.T) {
	lt, _ := stCore(t)
	c := lt.c
	v := newView(ui.Screen{ID: "wifi"})
	row := ui.Node{Kind: ui.KindItem, ID: "net:a", Title: "a", Wifi: &ui.WifiIcon{Bars: 7, Secured: true}}
	for _, tc := range []struct {
		features []string
		trailing string
		wifi     *ui.WifiIcon
	}{
		{[]string{"wifi"}, "", &ui.WifiIcon{Bars: 4, Secured: true}},
		{[]string{"digits"}, "█", nil},
		{nil, "█", nil},
	} {
		c.renderer = &RendererInfo{Features: tc.features}
		if tc.features == nil {
			c.renderer = nil
		}
		fn, ok := c.frameNode(&row, v, Device{})
		if !ok || fn.Trailing != tc.trailing || (fn.Wifi == nil) != (tc.wifi == nil) || fn.Wifi != nil && *fn.Wifi != *tc.wifi {
			t.Fatalf("features %v: trailing %q, wifi %+v", tc.features, fn.Trailing, fn.Wifi)
		}
	}
	c.renderer = nil
	own := row
	own.Trailing = "5 GHz"
	if fn, _ := c.frameNode(&own, v, Device{}); fn.Trailing != "5 GHz" {
		t.Fatalf("the app's trailing text became %q", fn.Trailing)
	}
	weak := ui.Node{Kind: ui.KindItem, ID: "net:b", Title: "b", Wifi: &ui.WifiIcon{Bars: 0}}
	if fn, _ := c.frameNode(&weak, v, Device{}); fn.Trailing != "▁" {
		t.Fatalf("no bars: %q", fn.Trailing)
	}
	if got := c.drawItem(&row, 40, false).Plain(); !strings.Contains(got, "█") {
		t.Fatalf("the text screen's row: %q", got)
	}
}
