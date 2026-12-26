package shell

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// sosCountryLines are the SOS's numbers by country, the default first, and
// where each line comes from. "table" is telephonyd's emergency table
// (telephonyd/src/emergency_table.hpp, from Android's emergency number
// database): the numbers it places as emergency calls in that country
// beside 112 and 911, which every phone places (3GPP TS 22.101). The last
// countries have no line of their own: 112, then the table's.
var sosCountryLines = []struct {
	country string
	want    []string
	source  string
}{
	{"CN", []string{"110", "120", "119"}, "table CN 110 120 119 122; 110 by default, 120 or 119 by choice, not 122 (road accidents): the owner, 2026-12-19"},
	{"HK", []string{"999", "112"}, "table HK 999; 112"},
	{"MO", []string{"999", "112"}, "table MO 999; 112"},
	{"TW", []string{"110", "119", "112"}, "table TW 110 (police) 119 (fire, ambulance); 112"},
	{"JP", []string{"110", "119", "118"}, "table JP 110 (police) 118 (coast guard) 119 (fire, ambulance)"},
	{"KR", []string{"112", "119", "122"}, "table KR 119 (fire, ambulance) 122 (coast guard), not its reporting lines 111 113 117 118 125; 112 (police)"},
	{"IN", []string{"112"}, "no table line; 112, India's (112.gov.in)"},
	{"US", []string{"911"}, "no table line; 911"},
	{"CA", []string{"911"}, "no table line; 911"},
	{"MX", []string{"911"}, "no table line; 911, Mexico's since 2017"},
	{"GB", []string{"999", "112"}, "table GB 999; 112"},
	{"AU", []string{"000", "112"}, "table AU 000; 112"},
	{"NZ", []string{"111"}, "table NZ 111"},
	{"DE", []string{"112"}, "no table line; 112, the EU's (Directive (EU) 2018/1972 art. 109)"},
	{"FR", []string{"112", "15", "17", "18"}, "table FR 15 (ambulance) 17 (police) 18 (fire); 112 first, the EU's"},
	{"IT", []string{"112", "113", "115", "118"}, "table IT 113 115 118; 112 first, the EU's"},
	{"ZA", []string{"112"}, "no table line; 112"},
}

// emergencyTable reads telephonyd's table: each country's own emergency
// numbers.
func emergencyTable(t *testing.T) map[string][]string {
	t.Helper()
	raw, err := os.ReadFile("../telephonyd/src/emergency_table.hpp")
	if err != nil {
		t.Fatal(err)
	}
	table := map[string][]string{}
	for _, m := range regexp.MustCompile(`\{"([A-Z]{2})", "[0-9 ]*", "([0-9 ]+)"\},`).FindAllStringSubmatch(string(raw), -1) {
		table[m[1]] = strings.Fields(m[2])
	}
	if len(table) < 100 || !slices.Equal(table["CN"], []string{"110", "120", "119", "122"}) {
		t.Fatalf("telephonyd's table read as %d countries, CN's %v", len(table), table["CN"])
	}
	return table
}

// In each country the SOS offers the country's line, every number of it
// one telephonyd's table makes an emergency call there; it calls the first
// with nothing chosen, and each of them chosen, and no other may be chosen.
// Before, China alone had a line: elsewhere 112 came first and 911 and
// every number telephonyd had came with it (Japan's 110 was not the
// default, the United States' 911 neither).
func TestSOSCountryNumbers(t *testing.T) {
	table := emergencyTable(t)
	c := menuCore(t)
	for _, x := range sosCountryLines {
		live := append([]string{"112", "911"}, table[x.country]...)
		for _, n := range x.want {
			if !slices.Contains(live, n) {
				t.Errorf("%s: %s is no emergency number there in telephonyd's table (%v)", x.country, n, live)
			}
		}
		c.tel = &telStatus{Emergency: live, EmergencyCountry: x.country}
		c.settings.SOSNumber = ""
		if got := c.sosNumbers(); !slices.Equal(got, x.want) || c.sosNumber() != x.want[0] {
			t.Errorf("%s (%s): offers %v and calls %s, want %v", x.country, x.source, got, c.sosNumber(), x.want)
			continue
		}
		for _, n := range live {
			err := c.sosSet(ui.SettingArgs{Key: ui.SettingSOSNumber, Text: n})
			if ok := slices.Contains(x.want, n); (err == nil) != ok || ok && c.sosNumber() != n {
				t.Errorf("%s: sos_number %s: %v, calls %s", x.country, n, err, c.sosNumber())
			}
		}
	}
}

// sosProfile is the profile of a SKU whose [profile] makes layer, its
// profile.d/20-product.json.
func sosProfile(t *testing.T, layer string) *Profile {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "20-product.json"), []byte(layer), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := LoadProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A SKU sold in India follows its law (its profile's sos_rule "IN"): the
// power key pressed three times quickly calls 112 at once, with no
// countdown and no alarm, before the contacts, who are texted where the
// phone is and called after. Before, three presses turned the screen off
// and on.
func TestSOSIndiasThreePresses(t *testing.T) {
	r := newSOSRig(t, "13800000001")
	c := r.c
	p := sosProfile(t, `{"product": "Kario", "sos_rule": "IN"}`)
	r.setStatus(func(s *telStatus) { s.Emergency, s.EmergencyCountry = []string{"112", "911"}, "IN" })
	var countdown, going, alarm bool
	r.loop(func() {
		c.profile = p
		for range 3 {
			c.PowerKey(false)
		}
		countdown, going, alarm = c.sos.countdown != nil, c.sos.run != nil, c.sysWant[sosSound]
	})
	if countdown || !going || alarm {
		t.Fatalf("three presses: a countdown %v, the SOS going %v, the alarm %v", countdown, going, alarm)
	}
	id := r.calling(1)
	until(t, c, "the text", func() bool { _, _, texts := r.got(); return len(texts) == 1 })
	r.event(id, "112", "ended", "remote")
	r.calling(2)
	dials, _, texts := r.got()
	if !slices.Equal(dials, []string{"112", "13800000001"}) {
		t.Errorf("dialled %v, want 112, then the contact", dials)
	}
	if want := tr.T("The phone calls %s, then my emergency contacts.", "112"); texts[0].To != "13800000001" || !strings.Contains(texts[0].Text, want) {
		t.Errorf("texted %s %q, want it to say %q", texts[0].To, texts[0].Text, want)
	}
}

// Without a rule, or with one the SOS does not know, nothing changes: three
// presses do not start the SOS, five bring the countdown.
func TestSOSFivePressesWithoutARule(t *testing.T) {
	for _, layer := range []string{`{"product": "Kario"}`, `{"sos_rule": ""}`, `{"sos_rule": "XX"}`} {
		c := powerCore(t)
		c.profile = sosProfile(t, layer)
		for range 3 {
			c.PowerKey(false)
		}
		if c.sos.countdown != nil || c.sos.run != nil {
			t.Fatalf("%s: three presses started the SOS", layer)
		}
		for range 2 {
			c.PowerKey(false)
		}
		if c.sos.countdown == nil || c.sos.run != nil {
			t.Fatalf("%s: five presses: a countdown %v, the SOS going %v", layer, c.sos.countdown != nil, c.sos.run != nil)
		}
	}
}
