package main

import (
	"log"
	"slices"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Wi-Fi and Bluetooth: the radios the system drives (wifi.*,
// bt.*). A new protected network asks for its passphrase on a page of its
// own; pairing is confirmed in the system's dialog with the code the other
// device shows. A saved network is metered automatically (the system
// detects a phone's hotspot) or as the user says; on a metered one large
// background downloads wait.

func (p *app) loadRadios(then func()) {
	fresh := p.radios.load()
	var wifi ui.WifiState
	var bt ui.BTState
	var radio ui.RadioState
	p.a.Go(ui.CapWifiState, nil, &wifi, func(werr error) {
		p.a.Go(ui.CapBTState, nil, &bt, func(berr error) {
			p.a.Go(ui.CapRadioState, nil, &radio, func(rerr error) {
				if fresh() {
					if werr == nil {
						p.wifi = wifi
					}
					if berr == nil {
						p.bt = bt
					}
					if rerr == nil {
						p.radio = radio
					}
				}
				if held := p.radioHeld; held != "" && p.radioBackend(held) != "" {
					p.radioHeld = ""
					p.power(held)
				}
				p.pairSearch()
				p.loadHotspot(then)
			})
		})
	})
}

// Airplane mode and mobile data: switches on the root page, as on a
// feature phone; the power key's menu has airplane mode too.
func (p *app) airplaneItem() ui.Node {
	return ui.Node{Kind: ui.KindItem, ID: "airplane", Title: tr.T("Airplane mode"), Role: ui.RoleSwitch, Checked: p.radio.Airplane,
		Subtitle: tr.T("Turns off the mobile network, Wi-Fi and Bluetooth; emergency calls still go through"),
		Actions:  []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
}

func (p *app) mobileDataItem() ui.Node {
	sub := tr.T("Internet over the mobile network")
	switch {
	case p.radio.Airplane:
		sub = tr.T("Off while airplane mode is on")
	case p.radio.LimitHeld:
		sub = tr.T("Off: this cycle's data limit is used up")
	case p.radio.MobileData && p.radio.Data == "roaming" && p.radio.Roaming == "national":
		sub = tr.T("Off while roaming in your country: national roaming is off")
	case p.radio.MobileData && p.radio.Data == "roaming":
		sub = tr.T("Off while roaming abroad: data roaming is off")
	case p.radio.MobileData && p.radio.Data == "connected":
		sub = strings.Join(slices.DeleteFunc([]string{tr.T("Connected"), p.radio.APN, p.radio.Address}, func(s string) bool { return s == "" }), " · ")
	}
	toggle := ui.Action{ID: "toggle", Label: tr.T("Switch"), Primary: true}
	if p.radio.LimitHeld {
		toggle.Confirm = tr.T("Turn mobile data on anyway? This cycle's data limit is used up; it stays on until the cycle ends or the limit is raised.")
	}
	return ui.Node{Kind: ui.KindItem, ID: "mobiledata", Title: tr.T("Mobile data"), Subtitle: sub, Role: ui.RoleSwitch, Checked: p.radio.MobileData,
		Actions: []ui.Action{toggle}}
}

// watchMobile refreshes the radios' state every 2 seconds while the Mobile
// network page or the APN page is open: roaming and the data link change
// by themselves.
func (p *app) watchMobile() {
	p.mobileTick.start(p.a, func() bool {
		return slices.Contains(p.pages, groupPrefix+"mobile") || slices.Contains(p.pages, "apn")
	}, func() { p.loadRadio(p.updateMenu) })
}

// loadRadio asks for the mobile network's state alone (radio.state).
func (p *app) loadRadio(then func()) {
	fresh := p.radios.load()
	var radio ui.RadioState
	p.a.Go(ui.CapRadioState, nil, &radio, func(err error) {
		if err == nil && fresh() {
			was := p.radio
			p.radio = radio
			p.callWaitingRadio(was)
		}
		then()
	})
}

// Data roaming: off by default; turning it on warns of the charges first.
func (p *app) roamingItem() ui.Node {
	p.watchMobile()
	sub := tr.T("Mobile data on other countries' networks")
	switch {
	case p.radio.Roaming == "international" && p.radio.DataRoaming:
		sub = tr.T("Roaming abroad now · mobile data on")
	case p.radio.Roaming == "international":
		sub = tr.T("Roaming abroad now · mobile data off")
	}
	toggle := ui.Action{ID: "toggle", Label: tr.T("Switch"), Primary: true}
	if !p.radio.DataRoaming {
		toggle.Confirm = tr.T("Turn on data roaming? Abroad, apps then use mobile data over other carriers' networks, and roaming charges can be high.")
	}
	return ui.Node{Kind: ui.KindItem, ID: "roaming", Title: tr.T("Data roaming"), Subtitle: sub, Role: ui.RoleSwitch, Checked: p.radio.DataRoaming, Actions: []ui.Action{toggle}}
}

// National roaming (another network of the SIM's country, such as China
// Broadnet's SIMs on China Mobile's network): on by default, as carriers
// in one country seldom charge for it; it asks nothing either way.
func (p *app) nationalRoamingItem() ui.Node {
	sub := tr.T("Mobile data on other networks in your country")
	switch {
	case p.radio.Roaming == "national" && p.radio.NationalRoaming:
		sub = tr.T("National roaming now: mobile data works as at home")
	case p.radio.Roaming == "national":
		sub = tr.T("National roaming now · mobile data off")
	}
	return ui.Node{Kind: ui.KindItem, ID: "nationalroaming", Title: tr.T("National roaming"), Subtitle: sub, Role: ui.RoleSwitch, Checked: p.radio.NationalRoaming,
		Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
}

// VoLTE: the modem's IMS registration, which calls over 4G and 5G need.
// Only shown: the carrier and the modem decide it.
func (p *app) volteItem() ui.Node {
	word, sub := tr.T("Unknown"), tr.T("Known only on 4G or 5G, where the phone can read it from the modem")
	switch p.radio.IMS {
	case ui.IMSRegistered:
		word, sub = tr.T("Registered"), tr.T("Calls go over 4G and 5G")
	case ui.IMSRegistering:
		word, sub = tr.T("Registering…"), tr.T("Registering with the carrier for calls over 4G and 5G")
	case ui.IMSNotRegistered:
		word, sub = tr.T("Not registered"), tr.T("Not registered with the carrier: calls cannot go over 4G or 5G")
	case ui.IMSLimited:
		word, sub = tr.T("Limited"), tr.T("Registered with limited service: calls over 4G and 5G may fail")
	}
	return ui.Node{Kind: ui.KindItem, ID: "volte", Title: "VoLTE", Subtitle: sub, Trailing: word}
}

// mobilePage is Settings › Mobile network at the roaming switch that keeps
// mobile data down: the page of the system's roaming notice.
func (p *app) mobilePage() ui.Screen {
	s, _ := p.groupScreen(groupPrefix + "mobile")
	s.Focus = "roaming"
	if p.radio.Roaming == "national" {
		s.Focus = "nationalroaming"
	}
	return s
}

// eapMethods are the enterprise page's choices: WifiArgs.EAP and the label.
var eapMethods = []struct{ id, label, inner string }{
	{"peap", "PEAP", "MSCHAPv2"}, {"ttls-pap", "TTLS", "PAP"}, {"ttls", "TTLS", "MSCHAPv2"},
}

func eapName(i int) string { return eapMethods[i].label + " · " + eapMethods[i].inner }

func (p *app) wifiSummary() string {
	switch {
	case p.wifi.Backend == "":
		return tr.T("No Wi-Fi")
	case !p.wifi.Enabled && hsState.Enabled:
		return tr.T("Off while the personal hotspot is on")
	case !p.wifi.Enabled:
		return tr.T("Off")
	}
	for _, n := range p.wifi.Networks {
		if n.Connected {
			return tr.T("Connected to “%s”", n.SSID)
		}
	}
	return tr.T("On · not connected")
}

func (p *app) btSummary() string {
	switch {
	case p.bt.Backend == "":
		return tr.T("No Bluetooth")
	case !p.bt.Enabled:
		return tr.T("Off")
	}
	for _, d := range p.bt.Devices {
		if d.Connected {
			return tr.T("Connected to “%s”", d.Name)
		}
	}
	return tr.T("On")
}

func onOff(on bool) string { return map[bool]string{true: tr.T("On"), false: tr.T("Off")}[on] }

// radioBackend is the backend of page "wifi" or "bt"'s radio, "" until
// its daemon has said.
func (p *app) radioBackend(page string) string {
	return map[string]string{"wifi": p.wifi.Backend, "bt": p.bt.Backend}[page]
}

// hasRadio: the device has page's radio, by its daemon or, before that
// answers (a page opened as Settings starts), by the system's word in
// settings.get; known: either has said.
func (p *app) hasRadio(page string) (has, known bool) {
	if p.radioBackend(page) != "" {
		return true, true
	}
	if r := p.s.Radios; r != nil {
		return map[string]bool{"wifi": r.Wifi, "bt": r.Bluetooth}[page], true
	}
	return false, false
}

// powerRow is the switch of page's radio; its state is shown once known.
func (p *app) powerRow(page, title string, on bool) ui.Node {
	n := ui.Node{Kind: ui.KindItem, ID: "power", Title: title, Actions: []ui.Action{{ID: "toggle", Label: tr.T("Switch"), Primary: true}}}
	if p.radioBackend(page) != "" {
		n.Role, n.Checked = ui.RoleSwitch, on
	}
	return n
}

func (p *app) wifiScreen() ui.Screen {
	w := p.wifi
	s := ui.Screen{ID: "wifi", Title: "Wi-Fi", Busy: p.radioOpening || p.radioHeld == "wifi"}
	if has, known := p.hasRadio("wifi"); !has {
		if known || !p.radioOpening {
			s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("This device has no Wi-Fi"))}
		}
		return s
	}
	s.Body = []ui.Node{p.powerRow("wifi", "Wi-Fi", w.Enabled)}
	if !w.Enabled {
		return s
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Networks")))
	for _, n := range w.Networks {
		sub := map[string]string{"open": tr.T("Unsecured"), "psk": tr.T("Secured"), "8021x": tr.T("Enterprise network")}[n.Security]
		note := meteredNote(n)
		switch {
		case n.Connected:
			sub = tr.T("Connected")
			if note != "" {
				sub += " · " + note
			} else if w.Address != "" {
				sub += " · " + w.Address
			}
		case n.Known:
			sub = tr.T("Saved · %s", sub)
			if note != "" {
				sub += " · " + note
			}
		}
		node := ui.Node{Kind: ui.KindItem, ID: "net:" + n.SSID, Title: n.SSID, Subtitle: sub, Wifi: &ui.WifiIcon{Bars: n.Signal, Secured: n.Security != "open"}}
		if !n.Connected {
			node.Actions = append(node.Actions, ui.Action{ID: "join", Label: tr.T("Connect"), Primary: true})
		}
		if n.Known || n.Connected {
			node.Actions = append(node.Actions, ui.Action{ID: "metered", Label: tr.T(meteredLabel[n.MeteredChoice]), Key: "m"})
		}
		if n.Known {
			node.Actions = append(node.Actions, ui.Action{ID: "forget", Label: tr.T("Forget network"), Key: "d", Group: ui.GroupDanger})
		}
		s.Body = append(s.Body, node)
	}
	if len(w.Networks) == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Searching for networks…")))
	}
	return s
}

// meteredLabel is the metered action's label by the network's choice, and
// meteredNext the choice it switches to.
var (
	meteredLabel = map[string]string{"": "Metered: automatic", ui.MeteredYes: "Metered: yes", ui.MeteredNo: "Metered: no"}
	meteredNext  = map[string]string{"": ui.MeteredYes, ui.MeteredYes: ui.MeteredNo, ui.MeteredNo: ui.MeteredAuto}
)

// meteredNote says whether a network counts as metered, and why.
func meteredNote(n ui.WifiNet) string {
	switch {
	case n.MeteredChoice == ui.MeteredNo:
		return tr.T("Not metered (your choice)")
	case !n.Metered:
		return ""
	case n.MeteredChoice == ui.MeteredYes:
		return tr.T("Metered (your choice)")
	case n.MeteredHint == ui.MeteredHintDHCP:
		return tr.T("Metered: a phone's hotspot")
	}
	return tr.T("Metered: looks like a hotspot")
}

func passScreen(ssid string) ui.Screen {
	return ui.Screen{ID: "wifipass:" + ssid, Title: tr.T("Connect to “%s”", ssid), Body: []ui.Node{
		sdk.Styled(ui.StyleDim, tr.T("Enter the network's password. Only the system keeps it, to reconnect on its own.")),
		{Kind: ui.KindInput, ID: "pass", Placeholder: tr.T("Password"), Secret: true, Submit: "join"},
	}}
}

// eapScreen joins an enterprise (802.1X) network: the user's name and
// password, and the domain the server's certificate must name (as Android
// asks for it: without it any server could collect the password).
func (p *app) eapScreen(ssid string) ui.Screen {
	return ui.Screen{ID: "wifieap:" + ssid, Title: tr.T("Connect to “%s”", ssid), Body: []ui.Node{
		sdk.Styled(ui.StyleDim, tr.T("An enterprise network: your user name and password, and the domain of its server (your IT department gives it, e.g. radius.example.com). Only the system keeps them.")),
		{Kind: ui.KindInput, ID: "identity", Placeholder: tr.T("User name"), Keyboard: "email"},
		{Kind: ui.KindInput, ID: "pass", Placeholder: tr.T("Password"), Secret: true},
		{Kind: ui.KindInput, ID: "domain", Placeholder: tr.T("Server domain"), Keyboard: "email"},
		stepChoices(ui.Node{Kind: ui.KindItem, ID: "eap", Title: tr.T("Method"), Subtitle: tr.T("The server's certificate is checked against the system's")},
			p.eapMethod%len(eapMethods), indexes(len(eapMethods)), eapName),
		sdk.Button("join", tr.T("Connect"), "join"),
	}}
}

func (p *app) btScreen() ui.Screen {
	b := p.bt
	s := ui.Screen{ID: "bt", Title: tr.T("Bluetooth"), Busy: p.radioOpening || p.radioHeld == "bt"}
	if has, known := p.hasRadio("bt"); !has {
		if known || !p.radioOpening {
			s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("This device has no Bluetooth"))}
		}
		return s
	}
	power := p.powerRow("bt", tr.T("Bluetooth"), b.Enabled)
	if b.Backend != "" {
		power.Subtitle = tr.T("Device name: %s", b.Name)
	}
	s.Body = []ui.Node{power}
	if !b.Enabled {
		return s
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "pairnew", Title: tr.T("Pair new device"), Actions: []ui.Action{sdk.Open(tr.T("Open"))}})
	var paired []ui.Node
	for _, d := range b.Devices {
		if !d.Paired {
			continue
		}
		n := ui.Node{Kind: ui.KindItem, ID: "dev:" + d.Address, Title: d.Name}
		n.Subtitle = map[bool]string{true: tr.T("Connected"), false: tr.T("Paired")}[d.Connected]
		book := ui.Action{ID: "phonebook", Label: tr.T("Share contacts and call log"), Key: "c"}
		switch d.Phonebook {
		case "allowed":
			n.Subtitle += " · " + tr.T("Reads your contacts")
			book.Label = tr.T("Stop sharing contacts")
		case "denied":
			n.Subtitle += " · " + tr.T("No access to contacts")
		}
		n.Actions = []ui.Action{{ID: "send", Label: tr.T("Send a file"), Primary: true}, book,
			{ID: "forget", Label: tr.T("Unpair"), Key: "d", Group: ui.GroupDanger}}
		paired = append(paired, n)
	}
	if len(paired) > 0 {
		s.Body = append(append(s.Body, sdk.Section(tr.T("Paired devices"))), paired...)
	}
	return s
}

// Settings › Bluetooth › Pair new device searches for devices the way
// Android's page to pair one does (BluetoothDevicePairingDetailBase): while
// it is on top in the foreground, not while the device picked is being
// paired; a pairing that fails searches again, and one that succeeds
// closes the page. Opening it turns Bluetooth on if it is off. A system
// dialog or menu over the page (the palette, the pairing code) leaves the
// search on, as Android's dialogs do, or the devices found would vanish
// under it; the system stops the search when the screen goes off (and
// when the app leaves the front), so the keys coming back ask again.

// btPair is the page's state: open (until it is popped), the address
// being paired, the search last asked for, the app in the foreground.
type btPair struct {
	open      bool
	pairing   string
	searching bool
	front     bool
}

const btPairPage = "btpair"

func (p *app) btPairScreen() ui.Screen {
	b := p.bt
	s := ui.Screen{ID: btPairPage, Title: tr.T("Pair new device")}
	switch {
	case !b.Enabled:
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Turning Bluetooth on…"))}
		return s
	case p.pair.pairing != "":
		s.Body = []ui.Node{sdk.Styled(ui.StyleAccent, tr.T("Pairing with “%s”…", p.btName(p.pair.pairing)))}
	case p.pair.searching || b.Discovering:
		s.Body = []ui.Node{sdk.Styled(ui.StyleDim, tr.T("Searching for nearby devices…"))}
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Nearby devices")))
	near := 0
	for _, d := range b.Devices {
		if d.Paired {
			continue
		}
		n := ui.Node{Kind: ui.KindItem, ID: "dev:" + d.Address, Title: d.Name, Subtitle: d.Address}
		if p.pair.pairing == "" {
			n.Actions = []ui.Action{{ID: "pair", Label: tr.T("Pair"), Primary: true}}
		}
		s.Body = append(s.Body, n)
		near++
	}
	if near == 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No devices found yet")))
	}
	return s
}

func (p *app) btName(addr string) string {
	for _, d := range p.bt.Devices {
		if d.Address == addr {
			return d.Name
		}
	}
	return addr
}

// openPair opens Pair new device and starts searching.
func (p *app) openPair() {
	p.pair.open = true
	p.a.Push(p.btPairScreen())
	if !p.bt.Enabled && p.pair.front {
		on := true
		p.bt.Enabled, p.pair.searching = true, true
		p.a.Go(ui.CapBTSet, ui.BTArgs{Enabled: &on, Discover: &on}, nil, p.searched(true))
		return
	}
	p.pairSearch()
}

// pairSearch asks for the search the page wants now, when that changed.
func (p *app) pairSearch() {
	want := p.pair.open && p.a.Top() == btPairPage && p.pair.front && p.pair.pairing == "" && p.bt.Enabled
	if want == p.pair.searching {
		return
	}
	p.pair.searching = want
	p.a.Go(ui.CapBTSet, ui.BTArgs{Discover: &want}, nil, p.searched(want))
}

// searched: a search that did not start is asked for again at the next
// refresh; neither way is the user told (the page shows what the system
// does).
func (p *app) searched(on bool) func(error) {
	return func(err error) {
		if err != nil {
			log.Printf("bluetooth search %v: %v", on, err)
			if on && p.pair.searching {
				p.pair.searching = false
			}
		}
		p.loadRadios(p.refresh)
	}
}

// btFront, btFocus and btPopped follow the app's turn: the foreground,
// the keys back from a system dialog or the screen off, the pages popped.
func (p *app) btFront(on bool) {
	p.pair.front = on
	p.pairSearch()
}

func (p *app) btFocus(lost bool) {
	if !lost {
		p.pair.searching = false
		p.pairSearch()
	}
}

func (p *app) btPopped(id string) {
	if id == btPairPage {
		p.pair.open = false
	}
	p.pairSearch()
}

// pairDevice pairs the device picked, the search stopped meanwhile.
func (p *app) pairDevice(addr string) {
	p.pair.pairing = addr
	p.pairSearch()
	p.a.Update(p.btPairScreen())
	p.a.Go(ui.CapBTPair, ui.BTArgs{Address: addr}, nil, func(err error) {
		p.pair.pairing = ""
		if err == nil && p.pair.open && p.a.Top() == btPairPage {
			p.pair.open = false
			p.a.Pop()
		}
		if err != nil && !ui.Cancelled(err) {
			p.a.Toast(sdk.Reason(err))
		}
		p.pairSearch()
		p.loadRadios(p.refresh)
	})
}

// power is a press on the switch of page "wifi" or "bt", kept and shown at
// once. One before the radio's state is known (the page opened before its
// daemon first answered) waits for the state, and a second one takes it
// back: the radio switches from the state that comes, not from an Off it
// may never have been.
func (p *app) power(page string) {
	a := p.a
	screen, enabled := p.wifiScreen, &p.wifi.Enabled
	if page == "bt" {
		screen, enabled = p.btScreen, &p.bt.Enabled
	}
	if p.radioBackend(page) == "" {
		p.radioHeld = map[bool]string{true: page}[p.radioHeld != page]
		a.Update(screen())
		return
	}
	on := !*enabled
	*enabled = on
	answered := p.radios.press()
	a.Update(screen())
	switched := func(err error) {
		answered()
		if err != nil && !ui.Cancelled(err) {
			a.Toast(err.Error())
		}
		p.loadRadios(p.refresh)
	}
	if page == "bt" {
		a.Go(ui.CapBTSet, ui.BTArgs{Enabled: &on}, nil, switched)
		return
	}
	a.Go(ui.CapWifiSet, ui.WifiArgs{Enabled: &on}, nil, switched)
}

// radioAction handles what the Wi-Fi and Bluetooth pages do; false for the
// rest.
func (p *app) radioAction(e sdk.ActionEvent) bool {
	a := p.a
	after := func(err error) {
		if err != nil && !ui.Cancelled(err) {
			p.notKept(err, sdk.Reason(err))
		}
		p.loadRadios(p.refresh)
	}
	setRadio := func(args ui.RadioArgs) {
		p.updateMenu()
		answered := p.radios.press()
		var radio ui.RadioState
		a.Go(ui.CapRadioSet, args, &radio, func(err error) {
			last := answered()
			if err == nil {
				if last {
					p.radio = radio
				}
				after(nil)
				return
			}
			// The switch shown is not so: the system's state again.
			p.loadRadio(func() {
				p.updateMenu()
				after(err)
			})
		})
	}
	// The switches are kept and shown at once, as the volumes are: a second
	// press before the system's answer switches back.
	switch {
	case onMenu(e.Screen) && e.Node == "airplane":
		on := !p.radio.Airplane
		p.radio.Airplane = on
		setRadio(ui.RadioArgs{Airplane: &on})
	case onMenu(e.Screen) && e.Node == "mobiledata":
		on := !p.radio.MobileData
		p.radio.MobileData = on
		setRadio(ui.RadioArgs{MobileData: &on})
	case onMenu(e.Screen) && e.Node == "roaming":
		on := !p.radio.DataRoaming
		p.radio.DataRoaming = on
		setRadio(ui.RadioArgs{DataRoaming: &on})
	case onMenu(e.Screen) && e.Node == "nationalroaming":
		on := !p.radio.NationalRoaming
		p.radio.NationalRoaming = on
		setRadio(ui.RadioArgs{NationalRoaming: &on})
	case onMenu(e.Screen) && e.Node == "callwaiting":
		p.callWaitingPress()
	case onMenu(e.Screen) && (e.Node == "wifi" || e.Node == "bt"):
		page := p.wifiScreen
		if e.Node == "bt" {
			page = p.btScreen
		}
		p.radioPage, p.radioOpening = e.Node, true
		a.Push(page())
		p.loadRadios(func() {
			p.radioOpening = false
			a.Update(page())
		})
	case (e.Screen == "wifi" || e.Screen == "bt") && e.Node == "power":
		p.power(e.Screen)
	case e.Screen == "wifi" && e.Action == "join":
		ssid := strings.TrimPrefix(e.Node, "net:")
		a.Toast(tr.T("Connecting to “%s”", ssid))
		a.Go(ui.CapWifiConnect, ui.WifiArgs{SSID: ssid}, nil, func(err error) {
			if err != nil && strings.HasSuffix(err.Error(), ui.ErrNeedPassphrase) {
				a.Push(passScreen(ssid))
				return
			}
			if err != nil && strings.HasSuffix(err.Error(), ui.ErrNeedCredentials) {
				p.eapMethod = 0
				a.Push(p.eapScreen(ssid))
				return
			}
			after(err)
		})
	case e.Screen == "wifi" && e.Action == "metered":
		ssid := strings.TrimPrefix(e.Node, "net:")
		choice := ""
		for _, n := range p.wifi.Networks {
			if n.SSID == ssid {
				choice = n.MeteredChoice
			}
		}
		a.Go(ui.CapWifiSet, ui.WifiArgs{SSID: ssid, Metered: meteredNext[choice]}, nil, after)
	case e.Screen == "wifi" && e.Action == "forget":
		a.Go(ui.CapWifiForget, ui.WifiArgs{SSID: strings.TrimPrefix(e.Node, "net:")}, nil, after)
	case strings.HasPrefix(e.Screen, "wifipass:") && e.Action == "join":
		ssid := strings.TrimPrefix(e.Screen, "wifipass:")
		a.Toast(tr.T("Connecting to “%s”", ssid))
		a.Go(ui.CapWifiConnect, ui.WifiArgs{SSID: ssid, Passphrase: e.Value}, nil, func(err error) {
			if err == nil {
				a.Pop()
			}
			after(err)
		})
	case strings.HasPrefix(e.Screen, "wifieap:") && e.Node == "eap":
		if i, ok := chosen(e.Action, p.eapMethod%len(eapMethods), indexes(len(eapMethods))); ok {
			p.eapMethod = i
			a.Update(p.eapScreen(strings.TrimPrefix(e.Screen, "wifieap:")))
		}
	case strings.HasPrefix(e.Screen, "wifieap:") && e.Action == "join":
		ssid := strings.TrimPrefix(e.Screen, "wifieap:")
		eap := eapMethods[p.eapMethod%len(eapMethods)].id
		a.Toast(tr.T("Connecting to “%s”", ssid))
		a.Go(ui.CapWifiConnect, ui.WifiArgs{SSID: ssid, Identity: strings.TrimSpace(e.Fields["identity"]), Passphrase: e.Fields["pass"],
			Domain: strings.TrimSpace(e.Fields["domain"]), EAP: eap}, nil, func(err error) {
			if err == nil {
				a.Pop()
			}
			after(err)
		})
	case e.Screen == "bt" && e.Node == "pairnew":
		p.openPair()
	case e.Screen == btPairPage && e.Action == "pair" && p.pair.pairing == "":
		p.pairDevice(strings.TrimPrefix(e.Node, "dev:"))
	case e.Screen == "bt" && e.Action == "forget":
		a.Go(ui.CapBTForget, ui.BTArgs{Address: strings.TrimPrefix(e.Node, "dev:")}, nil, after)
	case e.Screen == "bt" && e.Action == "send":
		// The system lists the files and sends the one the user picks.
		a.Go(ui.CapBTSend, ui.BTArgs{Address: strings.TrimPrefix(e.Node, "dev:")}, nil, after)
	case e.Screen == "bt" && e.Action == "phonebook":
		addr := strings.TrimPrefix(e.Node, "dev:")
		allow := true
		for _, d := range p.bt.Devices {
			if d.Address == addr {
				allow = d.Phonebook != "allowed"
			}
		}
		a.Go(ui.CapBTSet, ui.BTArgs{Address: addr, Phonebook: &allow}, nil, after)
	default:
		return false
	}
	return true
}
