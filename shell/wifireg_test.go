package shell

import (
	"bytes"
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

// regWifi is a Wi-Fi radio that records the countries it is given.
type regWifi struct {
	simWifi
	set  []string
	fail error
}

func (w *regWifi) setCountry(alpha2 string) error {
	if w.fail != nil {
		return w.fail
	}
	w.set = append(w.set, alpha2)
	return nil
}

func TestWifiCountryFollowsWhereThePhoneIs(t *testing.T) {
	c := localeCore(t)
	if cc, from := c.wifiCountry(); cc != "" {
		t.Fatalf("no SIM, no SKU region: %s (%s), want none (the default region is a guess)", cc, from)
	}
	c.cfg.SKU.Region = "mx"
	if cc, from := c.wifiCountry(); cc != "MX" || from != "sku" {
		t.Fatalf("SKU: %s (%s)", cc, from)
	}
	c.settings.SimRegion = "ES"
	if cc, from := c.wifiCountry(); cc != "ES" || from != "sim" {
		t.Fatalf("last SIM: %s (%s)", cc, from)
	}
	c.locale.net = netInfo{Sim: "ready", SimMCC: "46000"}
	if cc, from := c.wifiCountry(); cc != "CN" || from != "sim" {
		t.Fatalf("SIM: %s (%s)", cc, from)
	}
	c.locale.net.NetMCC = "262"
	if cc, from := c.wifiCountry(); cc != "DE" || from != "network" {
		t.Fatalf("roaming in Germany: %s (%s)", cc, from)
	}
	c.settings.Region = "US"
	if cc, _ := c.wifiCountry(); cc != "DE" {
		t.Fatalf("a region chosen in Settings moved the Wi-Fi country to %s", cc)
	}
}

// Report 011: the 6T's 5 GHz network never authenticated, and the Shell
// never told cfg80211 the phone's country.
func TestSIMSetsTheWifiCountry(t *testing.T) {
	c := localeCore(t)
	w := &regWifi{}
	c.wifi = w
	c.applyLocale()
	if len(w.set) != 0 {
		t.Fatalf("set %v with nothing saying where the phone is", w.set)
	}
	c.networkSays(netInfo{Sim: "ready", SimMCC: "46000", NetMCC: "460"})
	if len(w.set) != 1 || w.set[0] != "CN" {
		t.Fatalf("a Chinese SIM on a Chinese network: set %v, want [CN]", w.set)
	}
	c.applyLocale()
	if len(w.set) != 1 {
		t.Fatalf("set again without a change: %v", w.set)
	}
	c.networkSays(netInfo{Sim: "ready", SimMCC: "46000", NetMCC: "334"})
	if len(w.set) != 2 || w.set[1] != "MX" {
		t.Fatalf("roaming in Mexico: set %v", w.set)
	}
}

func TestWifiCountryAtBootAndAfterAFailure(t *testing.T) {
	c := localeCore(t)
	c.settings.SimRegion = "CN"
	w := &regWifi{fail: errors.New("operation not permitted")}
	c.wifi = w
	c.applyWifiCountry()
	if c.locale.wifiCountry != "" {
		t.Fatalf("a failed request kept as set: %q", c.locale.wifiCountry)
	}
	w.fail = nil
	c.applyWifiCountry()
	if len(w.set) != 1 || w.set[0] != "CN" || c.locale.wifiCountry != "CN" {
		t.Fatalf("the last SIM's country after a failure: %v %q", w.set, c.locale.wifiCountry)
	}
}

func TestSimulatedWifiKeepsTheKernelsCountry(t *testing.T) {
	c := localeCore(t)
	c.wifi = newSimWifi()
	c.settings.SimRegion = "CN"
	c.applyWifiCountry()
	if c.locale.wifiCountry != "" {
		t.Fatalf("the simulated radio set %q on the test machine", c.locale.wifiCountry)
	}
	if _, ok := any(&iwdRadio{}).(wifiRegulator); !ok {
		t.Fatal("iwd's radio sets no country")
	}
}

// What "iw reg set CN" sends: the alpha2 as a NUL-terminated string.
func TestRegAlpha2Attr(t *testing.T) {
	want := []byte{7, 0, byte(unix.NL80211_ATTR_REG_ALPHA2), 0, 'C', 'N', 0, 0}
	if got := regAlpha2Attr("CN"); !bytes.Equal(got, want) {
		t.Fatalf("% x, want % x", got, want)
	}
	if a := nlAttrs(regAlpha2Attr("DE"))[unix.NL80211_ATTR_REG_ALPHA2]; string(a) != "DE\x00" {
		t.Fatalf("parsed back: %q", a)
	}
}
