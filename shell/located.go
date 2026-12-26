package shell

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/statefile"
)

// The country of the last position fix the Shell got, whatever it got it
// for (an app's request, the SOS, the parent's request, the network
// location service), and when: telephonyd's clue to the emergency numbers
// where no network says where the phone is (docs/04), told with the
// region (telRegion). No fix is taken for it, and only the country and the
// time are kept (shell/located.json), never the position. A fix at sea or
// in an area of no country's leaves the country as it was.

// locatedEvery: a fix in the country remembered moves its time, in the
// file and at telephonyd, only once it is this much later, so the file is
// written at most this often while an app follows the location; the time
// telephonyd holds is that much behind at most, against its limit of a day.
const locatedEvery = 10 * time.Minute

type locatedPlace struct {
	Country string `json:"country"` // location.Country's: ISO 3166-1, or CN-TW
	At      int64  `json:"at"`      // unix s
}

func (c *Core) locatedPath() string { return filepath.Join(c.cfg.StateDir, "shell", "located.json") }

// locatedNow is the country remembered, read from its file the first time.
func (c *Core) locatedNow() locatedPlace {
	if !c.loc.locatedRead {
		c.loc.locatedRead = true
		var p locatedPlace
		if c.cfg.StateDir != "" {
			if ok, _ := readState(c.log.Printf, c.locatedPath(), &p); ok && location.ValidCode(p.Country) && p.At > 0 {
				c.loc.located = p
			}
		}
	}
	return c.loc.located
}

// locatedFix remembers the country of a fix the Shell got (locHandOut),
// written off the loop, and tells telephonyd.
func (c *Core) locatedFix(lat, lon float64) {
	country := location.Country(lat, lon)
	if country == "" {
		return
	}
	now, was := c.now(), c.locatedNow()
	if country == was.Country && ago(now, time.Unix(was.At, 0)) < locatedEvery {
		return
	}
	c.loc.located = locatedPlace{Country: country, At: now.Unix()}
	if country != was.Country {
		c.log.Printf("location: the last fix is in %s (telephonyd's clue to the emergency numbers)", country)
	}
	if c.cfg.StateDir != "" {
		raw, _ := json.Marshal(c.loc.located)
		path := c.locatedPath()
		c.loc.locatedW.do(func() { _ = statefile.Write(path, raw, 0o600) })
	}
	c.telRegion()
}
