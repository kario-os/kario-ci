package main

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/ui"
)

// A city by name, for when the phone cannot tell where it is (no fix
// indoors, location off or not allowed): the user types its name or picks
// it, and the forecast stays on it, kept in the app's data directory, until
// they go back to their location.

type city struct {
	name     string
	lat, lon float64
}

// Geocoding is the app's own business; a small table stands in. name is
// the English one, the catalogs' key.
var cities = []city{
	{"Beijing", 39.90, 116.40}, {"Shanghai", 31.23, 121.47}, {"Guangzhou", 23.13, 113.26}, {"Shenzhen", 22.54, 114.06},
	{"Chengdu", 30.57, 104.07}, {"Chongqing", 29.56, 106.55}, {"Hangzhou", 30.27, 120.16}, {"Wuhan", 30.59, 114.31},
	{"Xi'an", 34.34, 108.94}, {"Nanjing", 32.06, 118.80}, {"Tianjin", 39.13, 117.20}, {"Hong Kong", 22.32, 114.17},
	{"Taipei", 25.03, 121.57},
}

// nearest is the name of the city nearest to l, as shown.
func nearest(l ui.Location) string {
	best, bd := "", math.MaxFloat64
	for _, c := range cities {
		if d := math.Hypot(c.lat-l.Lat, c.lon-l.Lon); d < bd {
			best, bd = c.name, d
		}
	}
	return tr.T(best)
}

// fold is a name as typed and compared: lower case, letters and digits.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// findCities are the cities whose English or shown name is q, or else
// those whose name starts with it.
func findCities(q string) []city {
	q = fold(q)
	if q == "" {
		return nil
	}
	var exact, prefix []city
	for _, c := range cities {
		en, shown := fold(c.name), fold(tr.T(c.name))
		switch {
		case q == en || q == shown:
			exact = append(exact, c)
		case strings.HasPrefix(en, q) || strings.HasPrefix(shown, q):
			prefix = append(prefix, c)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return prefix
}

func knownCity(name string) bool {
	for _, c := range cities {
		if c.name == name {
			return true
		}
	}
	return false
}

// picker is the city page; chosen is the city's English name, "" while the
// forecast follows the phone's location.
type picker struct {
	app    *sdk.App
	chosen string
	query  string
	found  []city
}

func (p *picker) path() string {
	if p.app.DataDir == "" {
		return ""
	}
	return filepath.Join(p.app.DataDir, "city.json")
}

func (p *picker) load() {
	var v struct {
		City string `json:"city"`
	}
	if raw, err := os.ReadFile(p.path()); err == nil && json.Unmarshal(raw, &v) == nil && knownCity(v.City) {
		p.chosen = v.City
	}
}

var writeFile = statefile.Write

// save keeps the choice for the next start. One the full disk refused
// has the system say so (its dialog, else its sentence; the app's own
// where the system cannot say): the forecast stays on it until the app
// ends.
func (p *picker) save() {
	if p.path() == "" {
		return
	}
	raw, _ := json.Marshal(map[string]string{"city": p.chosen})
	err := writeFile(p.path(), raw, 0o600)
	if err == nil {
		return
	}
	log.Print(err)
	if !sdk.StorageFull(err) {
		return
	}
	told, e := p.app.TellStorageFull()
	switch {
	case e != nil:
		p.app.Toast(tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again."))
	case !told.Shown:
		p.app.Toast(told.Text)
	}
}

func (p *picker) screen() ui.Screen {
	s := ui.Screen{ID: "city", Title: tr.T("Choose a city"), Focus: "name", Actions: []ui.Action{{ID: "find", Label: tr.T("Find")}}}
	s.Body = []ui.Node{{Kind: ui.KindInput, ID: "name", Value: p.query, Placeholder: tr.T("City name"), Submit: "find"}}
	list := cities
	switch {
	case p.query != "" && len(p.found) == 0:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("No city called “%s” here; pick one below", p.query)))
	case len(p.found) > 0:
		list = p.found
	}
	pick := func(id, title, sub string, on bool) ui.Node {
		n := ui.Node{Kind: ui.KindItem, ID: id, Title: title, Subtitle: sub, Actions: []ui.Action{{ID: "choose", Label: tr.T("Choose"), Primary: true}}}
		if on {
			n.Trailing = "✓"
		}
		return n
	}
	s.Body = append(s.Body, pick("here", tr.T("Use my location"), tr.T("The forecast follows where the phone is"), p.chosen == ""),
		sdk.Section(tr.T("Cities")))
	for _, c := range list {
		s.Body = append(s.Body, pick("c:"+c.name, tr.T(c.name), "", p.chosen == c.name))
	}
	return s
}

func (p *picker) show() {
	p.query, p.found = "", nil
	p.app.Push(p.screen())
}

// action takes the page's actions; true when the user chose (a city, or
// their location again).
func (p *picker) action(e sdk.ActionEvent) bool {
	name, isCity := strings.CutPrefix(e.Node, "c:")
	switch {
	case e.Action == "find":
		p.query = strings.TrimSpace(e.Fields["name"])
		p.found = findCities(p.query)
		if len(p.found) != 1 {
			p.app.Update(p.screen())
			return false
		}
		name = p.found[0].name
	case e.Node == "here":
		name = ""
	case isCity && knownCity(name):
	default:
		return false
	}
	p.chosen = name
	p.save()
	p.app.Pop()
	return true
}
