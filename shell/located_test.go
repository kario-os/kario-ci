package shell

import (
	"slices"
	"testing"
	"time"

	"github.com/kario-os/kario/location"
	"github.com/kario-os/kario/statefile"
)

// Every fix the Shell gets leaves its country and time in
// shell/located.json, never the position: in Strasbourg, then at sea (kept
// as it was), in Paris within locatedEvery (the time kept) and after it
// (the time moved), in Kehl (Germany at once). A Shell started again reads
// them back; a damaged file gives none, and shutting down waits for the
// write.
func TestEmergencyCountryOfTheLastFix(t *testing.T) {
	c := loopCore(t, t.TempDir())
	fix := func(lat, lon float64) (l locatedPlace) {
		_ = c.onLoop(func() error {
			c.locHandOut(location.Fix{Lat: lat, Lon: lon, AccuracyM: 10})
			l = c.locatedNow()
			return nil
		})
		return l
	}
	skew := func(d time.Duration) { _ = c.onLoop(func() error { c.clockSkew += d; return nil }) }
	onFile := func() (p locatedPlace) {
		t.Helper()
		if !c.loc.locatedW.flush(raceScale * time.Minute) {
			t.Fatal("located.json is still being written")
		}
		if ok, _ := readState(t.Logf, c.locatedPath(), &p); !ok {
			t.Fatal("no located.json")
		}
		return p
	}
	again := func() (l locatedPlace) {
		_ = c.onLoop(func() error {
			c.loc.locatedRead, c.loc.located = false, locatedPlace{}
			l = c.locatedNow()
			return nil
		})
		return l
	}

	start := time.Now().Unix()
	fr := fix(48.5818, 7.7510)
	if fr.Country != "FR" || fr.At < start || fr.At > time.Now().Unix() {
		t.Fatalf("Strasbourg: %+v", fr)
	}
	if got := onFile(); got != fr {
		t.Errorf("located.json has %+v, want %+v", got, fr)
	}
	if got := fix(45, -30); got != fr {
		t.Errorf("at sea: %+v, want %+v", got, fr)
	}
	skew(locatedEvery / 2)
	if got := fix(48.8566, 2.3522); got != fr {
		t.Errorf("Paris within %v: %+v, want %+v", locatedEvery, got, fr)
	}
	skew(locatedEvery)
	later := fix(48.8566, 2.3522)
	if later.Country != "FR" || later.At < fr.At+int64(locatedEvery*3/2/time.Second) {
		t.Errorf("Paris after %v: %+v", locatedEvery, later)
	}
	de := fix(48.5712, 7.8150)
	if de.Country != "DE" || de.At < later.At {
		t.Errorf("Kehl: %+v", de)
	}
	if got := onFile(); got != de {
		t.Errorf("located.json has %+v, want %+v", got, de)
	}
	if got := again(); got != de {
		t.Errorf("started again: %+v, want %+v", got, de)
	}
	for _, bad := range []string{`{"country":"de","at":1800000000}`, `{"country":"DE","at":0}`, `{"country":"DEU","at":1800000000}`, `{"country":"CN-","at":1800000000}`, `[]`} {
		if err := statefile.Write(c.locatedPath(), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := again(); got != (locatedPlace{}) {
			t.Errorf("%s: %+v", bad, got)
		}
	}
	if !slices.ContainsFunc(c.stopWriters(), func(w stateWriter) bool { return w.name == "located country" }) {
		t.Error("shutting down does not wait for located.json")
	}
}

// A fix in Taiwan, which the border table draws in China, is CN-TW, a
// part of China with emergency numbers of its own (telephonyd gives it
// Taiwan's): kept so in located.json and read back so by a Shell started
// again. The table used to say TW, and the Shell took two letters alone.
func TestEmergencyCountryInTaiwan(t *testing.T) {
	c := loopCore(t, t.TempDir())
	var tw, again locatedPlace
	_ = c.onLoop(func() error {
		c.locHandOut(location.Fix{Lat: 25.0330, Lon: 121.5654, AccuracyM: 10})
		tw = c.locatedNow()
		return nil
	})
	if tw.Country != "CN-TW" {
		t.Fatalf("Taipei: %+v, want CN-TW", tw)
	}
	if !c.loc.locatedW.flush(raceScale * time.Minute) {
		t.Fatal("located.json is still being written")
	}
	_ = c.onLoop(func() error {
		c.loc.locatedRead, c.loc.located = false, locatedPlace{}
		again = c.locatedNow()
		return nil
	})
	if again != tw {
		t.Errorf("started again: %+v, want %+v", again, tw)
	}
}
