package shell

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// wifiBootSim bounds the boot's watch on the simulated radio, which does
// not join by itself: the Shell's join is what the case waits for.
var wifiBootSim = wifiBootTimes{device: 5 * time.Second, power: 2 * time.Second, join: 2 * time.Second,
	settle: time.Second, poll: 100 * time.Millisecond}

// wifiBootStep is wifi-boot <ssid> <passphrase> [ms].
func (r *Runner) wifiBootStep(arg string) error {
	rest, ms := lastNum(arg, 90000)
	f := strings.Fields(rest)
	if len(f) != 2 {
		return errors.New("wifi-boot <ssid> <passphrase> [ms]")
	}
	c, ssid := r.C, f[0]
	w := &c.radios.wifiBoot
	if w.on {
		return errors.New("the boot's Wi-Fi watch is on already")
	}
	defer func() { w.since, w.times = time.Time{}, nil }()
	w.since = time.Now()
	switch radio := c.wifi.(type) {
	case *iwdRadio:
		if out, said, err := systemctl("restart", iwdUnit); err != nil {
			return fmt.Errorf("systemctl restart iwd: %v %s%s", err, out, said)
		}
		// The access point is iwd's too, on its second device.
		var err error
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(time.Second) {
			if err = radio.startAP(ssid, f[1]); err == nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("the access point after iwd's restart: %v", err)
		}
	case *simWifi:
		radio.reboot()
		w.times = &wifiBootSim
	default:
		return errors.New("wifi-boot: no Wi-Fi")
	}
	// As at a boot, the Shell has set no country yet.
	c.locale.wifiCountry = ""
	c.wifiAtBoot()
	if _, ok := r.waitFor(func(string) bool { return !w.on }, ms); !ok {
		return fmt.Errorf("the boot's Wi-Fi watch is still on after %d ms", ms)
	}
	var l wifiLink
	if _, ok := r.waitFor(func(string) bool { l, _ = c.wifi.link(); return l.ssid == ssid && l.addr != "" }, 10000); !ok {
		return fmt.Errorf("after the boot on %q with address %q, want %q with an address (%s; %s)", l.ssid, l.addr, ssid, w.said, wifiSeen(c.wifi))
	}
	fmt.Fprintf(r.Out, "PHONE-WIFI-BOOT: %s\n", w.said)
	return nil
}
