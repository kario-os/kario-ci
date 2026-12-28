package location

import (
	"math"
	"strings"
	"testing"
)

// Places on either side of borders that matter, a few hundred metres to a
// few kilometres from them, and at sea. The table is drawn as China sees
// it (the owner, 2026-12-23): Taiwan, Kinmen with it, is CN-TW, a part of
// China with numbers of its own (telephonyd gives it those of Taiwan's
// networks, 110 and 119), Hong Kong and Macau stay HK and MO (999), and
// South Tibet and Aksai Chin are China's. The table used to say TW for
// Taiwan and IN for South Tibet.
func TestCountryAtBorders(t *testing.T) {
	for _, c := range []struct {
		place    string
		lat, lon float64
		want     string
	}{
		{"Strasbourg, the cathedral", 48.5818, 7.7509, "FR"},
		{"Strasbourg, Port du Rhin", 48.5725, 7.7900, "FR"},
		{"Kehl, the town hall", 48.5723, 7.8156, "DE"},
		{"Kehl, the station", 48.5760, 7.8090, "DE"},
		{"Hong Kong, Central", 22.2819, 114.1580, "HK"},
		{"Hong Kong, Lok Ma Chau", 22.5106, 114.0710, "HK"},
		{"Hong Kong, Sheung Shui", 22.5015, 114.1280, "HK"},
		{"Shenzhen, Futian", 22.5431, 114.0579, "CN"},
		{"Shenzhen, Luohu", 22.5480, 114.1310, "CN"},
		{"Macau", 22.1987, 113.5439, "MO"},
		{"Zhuhai, Gongbei", 22.2220, 113.5480, "CN"},
		{"Geneva", 46.2044, 6.1432, "CH"},
		{"Annemasse", 46.1934, 6.2342, "FR"},
		{"Basel", 47.5596, 7.5886, "CH"},
		{"Weil am Rhein", 47.5936, 7.6208, "DE"},
		{"Tijuana", 32.5149, -117.0382, "MX"},
		{"San Diego", 32.7157, -117.1611, "US"},
		{"Windsor", 42.3149, -83.0364, "CA"},
		{"Detroit", 42.3314, -83.0458, "US"},
		{"Singapore", 1.2903, 103.8520, "SG"},
		{"Johor Bahru", 1.4600, 103.7600, "MY"},
		{"the Vatican", 41.9029, 12.4534, "VA"},
		{"Rome", 41.8933, 12.4829, "IT"},
		{"Monaco", 43.7384, 7.4246, "MC"},
		{"Maseru, in South Africa's hole", -29.3151, 27.4869, "LS"},
		{"Bloemfontein", -29.0852, 26.1596, "ZA"},
		{"Taipei", 25.0330, 121.5654, "CN-TW"},
		{"Kaohsiung", 22.6273, 120.3014, "CN-TW"},
		{"Kinmen, the airport", 24.4279, 118.3592, "CN-TW"},
		{"Xiamen, across from Kinmen", 24.4798, 118.0894, "CN"},
		{"South Tibet, Tawang", 27.5860, 91.8594, "CN"},
		{"Aksai Chin", 35.2000, 79.5000, "CN"},
		{"Beijing", 39.9042, 116.4074, "CN"},
		{"Gibraltar", 36.1408, -5.3536, "GI"},
		{"La Linea", 36.1680, -5.3470, "ES"},
		{"5 km off Hong Kong", 22.1800, 114.2000, "HK"},
		{"the Atlantic", 30, -40, ""},
		{"the Pacific", 0, -150, ""},
		{"the South China Sea", 15, 115, ""},
	} {
		if got := Country(c.lat, c.lon); got != c.want {
			t.Errorf("%s (%v, %v): %q, want %q", c.place, c.lat, c.lon, got, c.want)
		}
	}
}

func TestCountryOfNoPosition(t *testing.T) {
	for _, p := range [][2]float64{{math.NaN(), 7.75}, {48.58, math.NaN()}, {91, 0}, {0, 181}, {math.Inf(1), 0}} {
		if got := Country(p[0], p[1]); got != "" {
			t.Errorf("%v: %q", p, got)
		}
	}
}

// The outlines' format is Google's: its own example decodes.
func TestDecodePolyline(t *testing.T) {
	got, ok := decodePolyline("_p~iF~ps|U_ulLnnqC_mqNvxq`@", nil)
	want := []int32{3850000, -12020000, 4070000, -12095000, 4325200, -12645300}
	if !ok || len(got) != len(want) {
		t.Fatalf("%v %v", got, ok)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	for _, cut := range []string{"_p~iF~ps|U_ulL", "_p~iF~ps|U_ulLnnqC_mqN", "_p", " "} {
		if _, ok := decodePolyline(cut, nil); ok {
			t.Errorf("%q decoded", cut)
		}
	}
}

// Every ring decodes, and the file says where it comes from and that its
// source is in the public domain (scripts/license-check.py looks too).
// Taiwan is CN-TW, no country of its own.
func TestBordersFile(t *testing.T) {
	if !strings.Contains(bordersText, "Natural Earth") || !strings.Contains(bordersText, "public domain") ||
		!strings.Contains(bordersText, "ne_10m_admin_0_countries_chn.geojson") {
		t.Error("borders.txt does not name Natural Earth's China edition and its public domain")
	}
	rings, countries := 0, map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(bordersText, "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		iso, pts, _ := strings.Cut(line, " ")
		if p, ok := decodePolyline(pts, nil); !ok || len(p) < 6 || !ValidCode(iso) {
			t.Fatalf("a ring of %q does not decode", iso)
		}
		rings++
		countries[iso] = true
	}
	borders.once.Do(loadBorders)
	if len(borders.rings) != rings || len(countries) < 200 {
		t.Errorf("%d rings loaded of %d, %d countries", len(borders.rings), rings, len(countries))
	}
	if !countries["CN-TW"] || countries["TW"] || !countries["HK"] || !countries["MO"] {
		t.Errorf("CN-TW %v, TW %v, HK %v, MO %v; want Taiwan as CN-TW alone, Hong Kong and Macau as HK and MO",
			countries["CN-TW"], countries["TW"], countries["HK"], countries["MO"])
	}
}

func TestValidCode(t *testing.T) {
	for _, s := range []string{"FR", "CN", "CN-TW", "CN-HK", "GB-ENG", "FR-75"} {
		if !ValidCode(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{"", "F", "fr", "FRA", "C1", "CN-", "-TW", "CN-tw", "CN-TWXX", "CN-TW-1", "CN TW", "#"} {
		if ValidCode(s) {
			t.Errorf("%q taken", s)
		}
	}
}
