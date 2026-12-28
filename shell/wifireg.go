package shell

import (
	"golang.org/x/sys/unix"
)

// The Wi-Fi country: the regulatory domain cfg80211 holds the radio to,
// set as Android sets it, from where the phone is: the network's country,
// else the SIM's (the last SIM's while none is in), else the SKU's. Without
// any of them it is left to the kernel (the driver's or the world domain):
// a guess could switch off channels the phone's real country allows. The
// region chosen in Settings is the language's and the formats', not where
// the phone is, and is not used.

// wifiRegulator is a Wi-Fi radio whose country the Shell sets: only the
// phone's (iwd), so that the simulated radio never asks the kernel of the
// machine the tests run on.
type wifiRegulator interface {
	setCountry(alpha2 string) error
}

// wifiCountry is the Wi-Fi country and where it comes from ("network",
// "sim" or "sku"); "" when nothing says.
func (c *Core) wifiCountry() (string, string) {
	if r := regionByMCC(c.locale.net.NetMCC); r != "" {
		return r, "network"
	}
	if r, from := c.autoRegion(); from != "default" {
		return r, from
	}
	return "", ""
}

// applyWifiCountry sets the Wi-Fi country when it changed; a failed
// request is tried again at the next change of locale.
func (c *Core) applyWifiCountry() {
	w, ok := c.wifi.(wifiRegulator)
	if !ok {
		return
	}
	cc, from := c.wifiCountry()
	if cc == "" || cc == c.locale.wifiCountry {
		return
	}
	if b := &c.radios.wifiBoot; b.holding(c.now()) {
		if b.held != cc {
			b.held = cc
			c.log.Printf("wifi: country %s (%s) waits for the boot's Wi-Fi join", cc, from)
		}
		return
	}
	if err := w.setCountry(cc); err != nil {
		c.log.Printf("wifi: country %s (%s): %v", cc, from, err)
		return
	}
	c.locale.wifiCountry = cc
	c.log.Printf("wifi: country %s (%s)", cc, from)
}

func (r *iwdRadio) setCountry(alpha2 string) error { return setRegCountry(alpha2) }

// setRegCountry asks cfg80211 for a country's regulatory domain: REQ_SET_REG
// as a user hint, what "iw reg set <alpha2>" sends.
func setRegCountry(alpha2 string) error {
	fd, id, err := nl80211()
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	_, err = genlRequest(fd, id, unix.NL80211_CMD_REQ_SET_REG, regAlpha2Attr(alpha2))
	return err
}

func regAlpha2Attr(alpha2 string) []byte {
	return nlAttr(unix.NL80211_ATTR_REG_ALPHA2, append([]byte(alpha2), 0))
}
