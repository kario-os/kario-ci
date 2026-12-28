package shell

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Airplane mode and mobile data (Settings, the power menu; radio.state,
// radio.set). Airplane mode powers the modem's radio down (telephonyd),
// ends the personal hotspot (hotspot.go) and turns Wi-Fi and Bluetooth
// off, keeping the user's switches; the user may
// turn either on again meanwhile, which airplane mode then leaves on the
// next time too, and its end restores the switches as the user last set
// them (Android's behaviour). Dialing an emergency number powers the radio
// up (telephonyd does, whoever dials) and ends airplane mode so the
// emergency services can call back, as Android does. Mobile data off
// disconnects the cellular data link (telephonyd) and closes its interfaces
// in the firewall. Data roaming (off by default) lets the data link up on
// another country's network; turning it on asks first (Settings), and the
// status bar shows R while the phone roams abroad. Roaming on another
// network of the SIM's own country (national roaming) has a switch of its
// own, on by default, and shows no R. While a roaming switch keeps the
// link down the firewall closes the interfaces as for mobile data off, and
// a notification says why there is no mobile data until that ends. The
// switches are settings and hold across restarts;
// telephonyd keeps its own copy, so the modem starts as it was before the
// shell is up. The data plan's hard limit (datausage.go) holds mobile data
// off as the switch does, without moving it; the user turning the switch
// on then goes past the limit.

// airplaneMark is the status bar's network while airplane mode is on.
const airplaneMark = "✈"

// roamMark is the status bar's sign of roaming abroad, beside the bars;
// volteMark its sign of calls going over VoLTE, left of the network type.
const (
	roamMark  = "R"
	volteMark = "VoLTE"
)

// cutMobile names the firewall's cut of the cellular data interfaces.
const cutMobile = "mobile"

type radioShell struct {
	cut    []string // the interfaces the firewall closes now
	cutSet bool
	obex   obexState
	meter  meterState // metered.go
	cell   *cellNet   // the cellular link's addressing (cellnet.go)
	data   dataUsage  // what was used, and the data plan (datausage.go)
	// netBlocks: the apps' mobile data blocks in force (netpolicy.go).
	netBlocks map[string]string
	search    *App // the app whose Bluetooth search runs (radios.go)
	// netApps: the network as the apps are told it (netmove.go).
	netApps netAppsState
	// wifiBar: the station as the status bar shows it (wifibar.go).
	wifiBar wifiBarState
	// roamNote: the roaming kind the data roaming notification is up for,
	// "" while there is none.
	roamNote string
	// airplane runs airplane mode's switches one after another; while some
	// are under way (airplaneQueued) airplaneOn is the one the radios
	// followed last, with none they are as the setting. flips counts the
	// user's Wi-Fi and Bluetooth switches (airplaneSwitch).
	airplane       inOrder
	airplaneQueued int
	airplaneOn     bool
	flips          struct{ wifi, bt int }
	wifiBoot       wifiBoot // wifiboot.go
	wifiHold       wifiHold // wifistandby.go
}

func (c *Core) radioState() ui.RadioState {
	s := ui.RadioState{Airplane: c.settings.Airplane, MobileData: !c.dataOff(), DataRoaming: c.settings.DataRoaming,
		NationalRoaming: !c.settings.NationalRoamingOff, LimitHeld: c.dataLedger().held}
	if c.tel != nil {
		s.Cellular = map[bool]string{true: "on", false: "off"}[c.tel.Radio]
		s.Data, s.Roaming, s.APN = c.tel.DataState, c.tel.Roaming, c.tel.DataAPN
		s.IMS = firstNonEmpty(c.tel.IMS, ui.IMSUnknown)
		if l := c.tel.DataIP; l != nil && s.Data == "connected" {
			for _, ip := range []*cellIP{l.IPv4, l.IPv6} {
				if ip != nil && ip.Address != "" && s.Address == "" {
					s.Address = ip.Address
				}
			}
		}
	}
	return s
}

func (b *broker) dispatchAirplane(a *App, m ui.Msg, reply func(any, error)) {
	c := b.c
	if m.Cap != ui.CapRadioState && m.Cap != ui.CapRadioSet {
		c.capNotServed(a, m, reply)
		return
	}
	if m.Cap == ui.CapRadioState {
		reply(c.radioState(), nil)
		return
	}
	var args ui.RadioArgs
	_ = json.Unmarshal(m.Args, &args)
	if args.Airplane == nil && args.MobileData == nil && args.DataRoaming == nil && args.NationalRoaming == nil {
		reply(nil, errors.New("radio.set takes airplane, mobile_data, data_roaming or national_roaming"))
		return
	}
	if args.MobileData != nil {
		c.setMobileData(*args.MobileData)
	}
	if args.DataRoaming != nil || args.NationalRoaming != nil {
		c.setRoaming(args.DataRoaming, args.NationalRoaming)
	}
	if args.Airplane == nil {
		reply(c.radioState(), nil)
		return
	}
	c.setAirplane(*args.Airplane, func(err error) { reply(c.radioState(), err) })
}

// setMobileData is the user's switch; on while the plan's hard limit holds
// mobile data off goes past it (Settings asks first).
func (c *Core) setMobileData(on bool) {
	wasOff := c.dataOff()
	if on && c.dataLedger().held {
		c.passDataLimit()
	}
	if on == c.settings.MobileDataOff {
		c.settings.MobileDataOff = !on
		c.saveSettings()
	}
	c.applyMobileData(wasOff)
}

// dataOff: mobile data is off, by the user's switch or held by the plan's
// hard limit.
func (c *Core) dataOff() bool { return c.settings.MobileDataOff || c.dataLedger().held }

// applyMobileData hands mobile data's state to the firewall and telephonyd
// when it is no longer as wasOff.
func (c *Core) applyMobileData(wasOff bool) {
	if c.dataOff() == wasOff {
		return
	}
	on := wasOff
	c.applyDataCut()
	c.roamNotify()
	c.log.Printf("mobile data %v", on)
	if c.HasTelephony() {
		go func() {
			if err := c.telRPC(svc.TelDataSet, map[string]bool{"on": on}, nil); err != nil {
				c.log.Printf("mobile data: %v", err)
			}
		}()
	}
}

// setRoaming sets the data roaming and the national roaming switches (nil
// keeps one) and hands both to telephonyd.
func (c *Core) setRoaming(data, national *bool) {
	s := &c.settings
	if (data == nil || *data == s.DataRoaming) && (national == nil || *national != s.NationalRoamingOff) {
		return
	}
	if data != nil {
		s.DataRoaming = *data
	}
	if national != nil {
		s.NationalRoamingOff = !*national
	}
	c.saveSettings()
	c.log.Printf("data roaming %v, national roaming %v", s.DataRoaming, !s.NationalRoamingOff)
	if c.HasTelephony() {
		args := c.roamingArgs()
		go func() {
			if err := c.telRPC(svc.TelRoamingSet, args, nil); err != nil {
				c.log.Printf("data roaming: %v", err)
			}
		}()
	}
}

// roamingArgs is telephonyd's roaming.set for the settings.
func (c *Core) roamingArgs() map[string]bool {
	return map[string]bool{"on": c.settings.DataRoaming, "national": !c.settings.NationalRoamingOff}
}

// setAirplane switches airplane mode; done runs on the loop once the radios
// have followed. telephonyd refusing (an emergency call) undoes it, unless
// another switch was asked for since. A switch waits for the one before
// it, which records the user's Wi-Fi and Bluetooth switches only once
// their radios have followed: the end of an airplane mode that came on a
// moment ago (the power menu twice) brings back the switches it recorded,
// not those of before, and leaves the radios be if telephonyd refused it.
// Wi-Fi and Bluetooth change in their queues (radios.go), after the
// user's switches asked for before; a radio the user switched since the
// switch was asked for stays as they set it and is not recorded.
func (c *Core) setAirplane(on bool, done func(error)) {
	if on == c.settings.Airplane {
		done(nil)
		return
	}
	for _, call := range c.cells {
		if on && call.Emergency {
			done(errors.New(tr.T("Not during an emergency call")))
			return
		}
	}
	var hotspotOff func()
	if on {
		hotspotOff = c.hotspotOffFor()
	}
	q := &c.radios
	if q.airplaneQueued == 0 {
		q.airplaneOn = c.settings.Airplane
	}
	q.airplaneQueued++
	wifi, bt, tel, flips := c.wifi, c.bt, c.HasTelephony(), q.flips
	c.settings.Airplane = on
	c.saveSettings()
	c.log.Printf("airplane mode %v", on)
	end := func(err error) {
		q.airplaneQueued--
		switch {
		case err == nil:
			q.airplaneOn = on
		case q.airplaneQueued == 0:
			c.settings.Airplane = !on
			c.saveSettings()
		}
		done(err)
	}
	q.airplane.run(func() {
		if hotspotOff != nil {
			hotspotOff()
		}
		there := false
		_ = c.onLoop(func() error {
			there = q.airplaneOn == on
			return nil
		})
		if there {
			c.Post(func() {
				c.log.Printf("airplane mode %v: the radios are so already, the switch before failed", on)
				end(nil)
			})
			return
		}
		if tel {
			if err := c.telRPC(svc.TelRadioSet, map[string]bool{"on": !on}, nil); err != nil {
				c.Post(func() { end(c.radioRefusal(err)) })
				return
			}
		}
		var wasWifi, wasBT bool
		var s sysSettings
		var radios sync.WaitGroup
		_ = c.onLoop(func() error {
			s = c.settings
			if wifi != nil && q.flips.wifi == flips.wifi {
				radios.Add(1)
				c.wifiOrder.run(func() {
					wasWifi, _ = airplaneRadios(wifi, nil, on, s)
					radios.Done()
				})
			}
			if bt != nil && q.flips.bt == flips.bt {
				radios.Add(1)
				c.btOrder.run(func() {
					_, wasBT = airplaneRadios(nil, bt, on, s)
					radios.Done()
				})
			}
			return nil
		})
		radios.Wait()
		c.Post(func() {
			wifiAsked, btAsked := q.flips.wifi == flips.wifi, q.flips.bt == flips.bt
			switch {
			case on:
				if wifiAsked {
					c.settings.AirplaneWifi = wasWifi
				}
				if btAsked {
					c.settings.AirplaneBT = wasBT
				}
				c.saveSettings()
			case wifi != nil || bt != nil:
				// The switches it brought back are the user's from now on.
				if wifiAsked {
					c.settings.WifiOff = wifi != nil && !s.AirplaneWifi
				}
				if btAsked {
					c.settings.BTOff = bt != nil && !s.AirplaneBT
				}
				c.saveSettings()
			}
			c.netMoved()
			end(nil)
		})
	})
}

// radioRefusal is telephonyd's refusal of airplane mode's switch in the
// user's language: an emergency call it has before the Shell knows of it,
// or no answer (telephonyd away or restarting); its words go to the log.
func (c *Core) radioRefusal(err error) error {
	c.log.Printf("airplane mode: telephonyd: %v", err)
	if err.Error() == svc.TelErrEmergencyCall {
		return errors.New(tr.T("Not during an emergency call"))
	}
	return errors.New(tr.T("The phone service did not answer, so airplane mode did not change. Try again."))
}

// airplaneRadios turns Wi-Fi and Bluetooth off for airplane mode, but not
// one the user turned on in it before, and reports how they were; at its
// end it brings back the user's switches.
func airplaneRadios(wifi wifiRadio, bt btRadio, on bool, s sysSettings) (wasWifi, wasBT bool) {
	if wifi != nil {
		if on {
			st, err := wifi.state()
			wasWifi = err == nil && st.Enabled
			if wasWifi && !s.KeepWifi {
				_ = wifi.setEnabled(false)
			}
		} else {
			_ = wifi.setEnabled(s.AirplaneWifi)
		}
	}
	if bt != nil {
		if on {
			st, err := bt.state()
			wasBT = err == nil && st.Enabled
			if wasBT && !s.KeepBT {
				_ = bt.setEnabled(false)
			}
		} else {
			_ = bt.setEnabled(s.AirplaneBT)
		}
	}
	return wasWifi, wasBT
}

// airplaneSwitch records the user turning Wi-Fi or Bluetooth on or off:
// counted for airplane mode's switches under way, and in airplane mode it
// holds when airplane mode ends, and airplane mode leaves the radio on the
// next time if it is on.
func (c *Core) airplaneSwitch(capName string, on bool) {
	s := &c.settings
	switch capName {
	case ui.CapWifiSet:
		c.radios.flips.wifi++
		if s.Airplane {
			s.AirplaneWifi, s.KeepWifi = on, on
		}
	case ui.CapBTSet:
		c.radios.flips.bt++
		if s.Airplane {
			s.AirplaneBT, s.KeepBT = on, on
		}
	default:
		return
	}
	if s.Airplane {
		c.saveSettings()
	}
}

// syncRadio brings telephonyd's switches to the settings when it
// (re)connects: it may have started with an older copy.
func (c *Core) syncRadio() {
	radio, data := !c.settings.Airplane, !c.dataOff()
	roaming := c.roamingArgs()
	for _, sw := range []struct {
		method string
		args   map[string]bool
		same   bool
	}{
		{svc.TelRadioSet, map[string]bool{"on": radio}, radio == c.tel.Radio},
		{svc.TelDataSet, map[string]bool{"on": data}, data == c.tel.Data},
		{svc.TelRoamingSet, roaming, roaming["on"] == c.tel.DataRoaming && roaming["national"] == c.tel.NationalRoaming},
	} {
		if sw.same {
			continue
		}
		go func() {
			if err := c.telRPC(sw.method, sw.args, nil); err != nil {
				c.log.Printf("telephony %s: %v", sw.method, err)
			}
		}()
	}
	c.applyDataCut()
}

// emergencyRadio ends airplane mode for an emergency call: telephonyd has
// powered the radio up for it, and the emergency services may call back.
func (c *Core) emergencyRadio(call ui.TelCall) {
	if !call.Emergency || !c.settings.Airplane || call.State == "ended" {
		return
	}
	c.setAirplane(false, func(err error) {
		if err != nil {
			c.log.Printf("airplane mode: %v", err)
			return
		}
		c.showToast(tr.T("Airplane mode is off for the emergency call"))
	})
}

// dataNet is the status bar's network type: none without the data link,
// as phones then show only the bars.
func (c *Core) dataNet() string {
	if c.dataOff() || c.tel.DataState != "connected" {
		return ""
	}
	return c.tel.RAT
}

// netLabel is the status bar's word beside the bars: the data link's
// network type, and R while roaming abroad.
func (c *Core) netLabel() string {
	net := c.dataNet()
	if c.tel.Roaming != "international" {
		return net
	}
	if net == "" {
		return roamMark
	}
	return net + " " + roamMark
}

// volte: the status bar's VoLTE mark is up, while the phone is registered
// on 4G or 5G with IMS registered (calls go over VoLTE), whatever the data
// link does.
func (c *Core) volte() bool {
	return c.tel != nil && c.tel.Registered && (c.tel.RAT == "4G" || c.tel.RAT == "5G") && c.tel.IMS == ui.IMSRegistered
}

// roamHeld: mobile data is on but the phone roams where a roaming switch
// keeps the data link down.
func (c *Core) roamHeld() bool { return c.tel != nil && !c.dataOff() && c.tel.DataState == "roaming" }

// roamNotify keeps a notification up, in Settings' name, while a roaming
// switch keeps mobile data down: it comes, with a banner, each time that
// begins, and goes when it ends; one the user cleared stays away until the
// next time.
func (c *Core) roamNotify() {
	kind := ""
	if c.roamHeld() {
		kind = firstNonEmpty(c.tel.Roaming, "international")
	}
	s := c.appByID(healthApp)
	if kind == c.radios.roamNote || s == nil {
		return
	}
	c.radios.roamNote = kind
	if kind == "" {
		if c.locDropNotif(s, ui.NotifDataRoaming) {
			c.updateLight()
			if c.sys != nil {
				c.refreshSystemTop()
			}
		}
		return
	}
	network := firstNonEmpty(c.tel.Operator, tr.T("another network"))
	body := tr.T("The phone is on %s abroad and data roaming is off. To use mobile data there, turn data roaming on in Settings › Mobile network; roaming charges can be high.", network)
	if kind == "national" {
		body = tr.T("The phone is on %s, another network in your country, and national roaming is off. To use mobile data there, turn national roaming on in Settings › Mobile network.", network)
	}
	c.log.Printf("mobile data down while roaming (%s); notified", kind)
	c.addNotif(s, ui.Notification{ID: ui.NotifDataRoaming, Title: tr.T("No mobile data while roaming"), Body: body})
}

// dataCut: the cellular data interfaces the firewall closes now.
func (c *Core) dataCut() []string {
	if c.tel != nil && (c.dataOff() || c.roamHeld()) {
		return c.tel.DataIfaces
	}
	return nil
}

// applyDataCut closes the cellular data interfaces telephonyd reports in
// the firewall while mobile data is off or a roaming switch keeps the link
// down, and opens them again. Without telephonyd the last cut stays.
func (c *Core) applyDataCut() {
	if c.traffic == nil || (c.tel == nil && c.dataOff()) {
		return
	}
	ifaces := c.dataCut()
	if c.radios.cutSet && slices.Equal(ifaces, c.radios.cut) {
		return
	}
	if err := c.traffic.fw.ApplyCut(cutMobile, ifaces); err != nil {
		c.log.Printf("mobile data: firewall: %v", err)
		return
	}
	c.radios.cut, c.radios.cutSet = slices.Clone(ifaces), true
	c.log.Printf("mobile data: the firewall closes %v", ifaces)
}

// toggleAirplane is the power menu's entry; a refusal says why in the
// user's words, as Settings shows it.
func (c *Core) toggleAirplane() {
	on := !c.settings.Airplane
	c.setAirplane(on, func(err error) {
		switch {
		case err != nil:
			c.showToast(err.Error())
		case on:
			c.showToast(tr.T("Airplane mode on"))
		default:
			c.showToast(tr.T("Airplane mode off"))
		}
	})
}
