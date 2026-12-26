package location

import (
	_ "embed"
	"math"
	"strings"
	"sync"
)

// The countries' outlines, offline: borders.txt, which borders.py writes
// from Natural Earth's admin-0 countries at 1:10m as China sees them
// (public domain), simplified. A line is a ring of a country: its code
// (ValidCode), then its points, latitude and longitude in steps of
// borderStep degree, each the difference from the one before, in Google's
// encoded polyline format.
//
//go:embed borders.txt
var bordersText string

const borderStep = 0.002

// TerritorialSeaM: a position on no country's outline is the country whose
// outline is nearest within it (12 nautical miles, UNCLOS art. 3): its
// waters, and its land where borders.py simplified a coast far from any
// other country's (by up to 0.1 degree, 11 km).
const TerritorialSeaM = 22224.0

type borderRing struct {
	iso string
	pts string
	// In borderSteps.
	minY, minX, maxY, maxX int32
}

var borders struct {
	once  sync.Once
	rings []borderRing
}

func loadBorders() {
	var buf []int32
	for _, line := range strings.Split(bordersText, "\n") {
		iso, pts, ok := strings.Cut(line, " ")
		if !ok || !ValidCode(iso) {
			continue
		}
		if buf, ok = decodePolyline(pts, buf[:0]); !ok || len(buf) < 6 {
			continue
		}
		r := borderRing{iso: iso, pts: pts, minY: math.MaxInt32, minX: math.MaxInt32, maxY: math.MinInt32, maxX: math.MinInt32}
		for i := 0; i < len(buf); i += 2 {
			r.minY, r.maxY = min(r.minY, buf[i]), max(r.maxY, buf[i])
			r.minX, r.maxX = min(r.minX, buf[i+1]), max(r.maxX, buf[i+1])
		}
		borders.rings = append(borders.rings, r)
	}
}

// decodePolyline appends to out the points (y, x pairs) of an encoded
// polyline; false for a cut or odd one.
func decodePolyline(s string, out []int32) ([]int32, bool) {
	var y, x, v int32
	shift, n := 0, 0
	for i := 0; i < len(s); i++ {
		b := int32(s[i]) - 63
		if b < 0 || b > 63 || shift > 30 {
			return out, false
		}
		v |= (b & 0x1f) << shift
		shift += 5
		if b >= 0x20 {
			continue
		}
		d := v >> 1
		if v&1 != 0 {
			d = ^d
		}
		if n%2 == 0 {
			y += d
		} else {
			x += d
			out = append(out, y, x)
		}
		v, shift, n = 0, 0, n+1
	}
	return out, shift == 0 && n%2 == 0
}

// ValidCode says whether s is a code Country may answer: ISO 3166-1 (two
// capital letters), or ISO 3166-2 (those, a hyphen and up to three
// capital letters or digits), as CN-TW.
func ValidCode(s string) bool {
	country, sub, ok := strings.Cut(s, "-")
	if len(country) != 2 || ok && (sub == "" || len(sub) > 3) {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9' && i > 2, c == '-' && i == 2:
		default:
			return false
		}
	}
	return true
}

// Country is the country (ISO 3166-1, as Natural Earth's China edition
// names it: HK, MO) a position is in, or off whose coast it is within
// TerritorialSeaM; for Taiwan, which that edition draws in China, CN-TW
// (ISO 3166-2), which has numbers of its own. "" at sea, in an area
// Natural Earth gives no code (Bir Tawil), or for no position. Near a
// border the outlines are good to about half a kilometre.
func Country(lat, lon float64) string {
	if !(lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180) {
		return ""
	}
	borders.once.Do(loadBorders)
	y, x := lat/borderStep, lon/borderStep
	var buf []int32
	in := map[string]bool{}
	var order []string
	for _, r := range borders.rings {
		if y < float64(r.minY) || y > float64(r.maxY) || x < float64(r.minX) || x > float64(r.maxX) {
			continue
		}
		buf, _ = decodePolyline(r.pts, buf[:0])
		inside := false
		for i, j := 0, len(buf)-2; i < len(buf); j, i = i, i+2 {
			ay, ax, by, bx := float64(buf[i]), float64(buf[i+1]), float64(buf[j]), float64(buf[j+1])
			if (ay > y) != (by > y) && x < ax+(y-ay)*(bx-ax)/(by-ay) {
				inside = !inside
			}
		}
		if inside {
			if _, seen := in[r.iso]; !seen {
				order = append(order, r.iso)
			}
			in[r.iso] = !in[r.iso]
		}
	}
	for _, iso := range order {
		if in[iso] {
			return iso
		}
	}
	// Metres per step north and east, near the position.
	my := metresPerDegree * borderStep
	mx := my * math.Max(math.Cos(lat*math.Pi/180), 0.01)
	dy, dx := TerritorialSeaM/my, TerritorialSeaM/mx
	best, nearest := TerritorialSeaM, ""
	for _, r := range borders.rings {
		if y < float64(r.minY)-dy || y > float64(r.maxY)+dy || x < float64(r.minX)-dx || x > float64(r.maxX)+dx {
			continue
		}
		buf, _ = decodePolyline(r.pts, buf[:0])
		for i, j := 0, len(buf)-2; i < len(buf); j, i = i, i+2 {
			ay, ax := (float64(buf[i])-y)*my, (float64(buf[i+1])-x)*mx
			by, bx := (float64(buf[j])-y)*my, (float64(buf[j+1])-x)*mx
			ey, ex := by-ay, bx-ax
			t := 0.0
			if l := ey*ey + ex*ex; l > 0 {
				t = math.Max(0, math.Min(1, -(ay*ey+ax*ex)/l))
			}
			if d := math.Hypot(ay+t*ey, ax+t*ex); d < best {
				best, nearest = d, r.iso
			}
		}
	}
	return nearest
}
