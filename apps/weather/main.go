// Weather: the location in the foreground (the location permission; My
// location follows it live, here.go), and an hourly background refresh
// through system jobs, so the app is current without staying resident; the
// refresh has the location too if the user allows it all the time, which
// the app asks for only when the user picks "Follow me in the background"
// (location.background, a step after the location while in use). A city
// the user chooses by name takes the location's place (city.go). The
// forecast is simulated (no weather service).
package main

import (
	"fmt"
	"hash/fnv"
	"log"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// reason is why the location failed, as the user reads it.
func reason(err error) string {
	s := err.Error()
	switch {
	case strings.HasSuffix(s, ui.ErrLocationOff):
		return tr.T("Location is off in Settings")
	case strings.HasSuffix(s, ui.ErrLocationUnavailable):
		return tr.T("This phone has no way to find where it is")
	case strings.Contains(s, ui.ErrLocationTimeout):
		return tr.T("No fix in time: outdoors the first satellite fix can take a few minutes, indoors there may be none")
	case strings.Contains(s, "permission denied"):
		return tr.T("Weather is not allowed your location")
	}
	return sdk.Reason(err)
}

// unitFahrenheit is the manifest's choice of units (settings: units) for
// Fahrenheit.
const unitFahrenheit = "\u534e\u6c0f"

var conditions = []string{"Sunny", "Cloudy", "Overcast", "Light rain", "Showers"}

// forecast is deterministic for a city (its name as shown) and day, so it
// reads like data.
func forecast(city string, day time.Time) (low, high int, cond string) {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s%s", city, day.In(sdk.Zone()).Format("2006-01-02"))
	v := h.Sum32()
	low = 8 + int(v%10)
	return low, low + 5 + int(v/10%6), tr.T(conditions[v/100%uint32(len(conditions))])
}

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	newWeather(app)
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// newWeather is the app on app, with its handlers set.
func newWeather(app *sdk.App) {
	city, updated, refreshes, located := tr.T("Beijing"), time.Time{}, 0, false
	// locating: a refresh waits for the location; why: it failed, as said.
	locating, why := false, ""
	pick := &picker{app: app}
	// The unit is the user's choice in Settings › App settings (declared in
	// the manifest, kept by the system).
	fahrenheit, days := false, 3
	deg := func(c int) string {
		if fahrenheit {
			return fmt.Sprintf("%d°F", c*9/5+32)
		}
		return fmt.Sprintf("%d°C", c)
	}
	screen := func() ui.Screen {
		now := time.Now().In(sdk.Zone())
		low, high, cond := forecast(city, now)
		where := city
		if !located && pick.chosen == "" {
			where = tr.T("%s (not located)", city)
		}
		s := ui.Screen{ID: "main", Title: tr.T("Weather"), Busy: locating, Actions: []ui.Action{{ID: "refresh", Label: tr.T("Refresh"), Key: "r"}, {ID: "share", Label: tr.T("Share"), Key: "s"},
			{ID: "here", Label: tr.T("My location"), Key: "l"}, {ID: "city", Label: tr.T("Choose a city"), Key: "c"},
			{ID: "always", Label: tr.T("Follow me in the background"), Key: "b"}}}
		s.Body = append(s.Body, sdk.Styled(ui.StyleTitle, where))
		switch {
		case pick.chosen != "":
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("The city you chose")))
		case !located && why != "":
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, why), sdk.Styled(ui.StyleDim, tr.T("Or choose a city from the menu")))
		}
		s.Body = append(s.Body,
			sdk.Styled(ui.StyleBig, deg((low+high)/2)+" "+cond),
			sdk.Styled(ui.StyleDim, tr.T("Today %s–%s", deg(low), deg(high))),
			sdk.Section(tr.T("Next %d days", days)))
		for i := 1; i <= days; i++ {
			d := now.AddDate(0, 0, i)
			l, h, c := forecast(city, d)
			s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: fmt.Sprint("d", i), Title: d.Format(tr.T("Jan 2")), Subtitle: c,
				Trailing: deg(l) + "–" + deg(h)})
		}
		s.Body = append(s.Body,
			sdk.Styled(ui.StyleDim, tr.T("Updated %s · %d background refreshes · simulated data", updated.In(sdk.Zone()).Format("15:04"), refreshes)))
		return s
	}
	// askOnScreen: the location was refused because the app was not on the
	// screen (a job started it); it is asked for again once it is. The
	// refusal can come after the app is on the screen again (the SDK runs
	// an answer's callback after the messages that came behind it), so
	// shown counts its times on the screen: a request made before the
	// latest is asked again at once.
	askOnScreen, onScreen, shown := false, false, 0
	var locate func()
	locate = func() {
		locating = true
		app.Update(screen())
		var l ui.Location
		asked := shown
		app.Go(ui.CapLocationGet, nil, &l, func(err error) {
			locating, askOnScreen = false, false
			switch {
			case pick.chosen != "":
			case err == nil:
				city, located, why = nearest(l), true, ""
			case strings.HasSuffix(err.Error(), ui.ErrLocationBackground):
				askOnScreen = true
			default:
				why = reason(err)
			}
			updated = time.Now()
			app.Update(screen())
			if askOnScreen && onScreen && shown != asked {
				askOnScreen = false
				locate()
			}
		})
	}
	// follow shows the chosen city, or looks for the phone's location.
	follow := func() {
		if pick.chosen == "" {
			locate()
			return
		}
		city, updated = tr.T(pick.chosen), time.Now()
		app.Update(screen())
	}
	app.OnLifecycle = func(state string) {
		if onScreen = state == ui.StateForeground; onScreen {
			shown++
		}
		if onScreen && askOnScreen {
			locate()
		}
	}
	// widget keeps the standby line in step with the forecast and unit.
	widget := func() {
		low, high, cond := forecast(city, time.Now())
		app.Go(ui.CapWidgetSet, ui.WidgetArgs{Text: city + " " + cond + " " + deg((low+high)/2), Arg: "today"}, nil, func(error) {})
	}
	loadUnit := func(then func()) {
		var v map[string]any
		app.Go(ui.CapAppSettings, nil, &v, func(error) {
			fahrenheit = v["units"] == unitFahrenheit
			if n, ok := v["days"].(float64); ok {
				days = int(n)
			}
			then()
		})
	}
	app.OnStart = func(string) {
		updated = time.Now()
		if pick.load(); pick.chosen != "" {
			city = tr.T(pick.chosen)
		}
		loadUnit(func() { app.Update(screen()); widget() })
		app.Reset(screen())
		if pick.chosen == "" {
			locate()
		}
		app.Go(ui.CapJobSchedule, ui.JobArgs{ID: "refresh", EveryMin: 60}, nil, func(err error) {
			if err != nil {
				app.Toast(tr.T("Cannot schedule the background refresh: %s", sdk.Reason(err)))
			}
		})
		// Dropping old forecasts can wait for the charger.
		app.Go(ui.CapJobSchedule, ui.JobArgs{ID: "cleanup", EveryMin: 24 * 60, Charging: true}, nil, func(error) {})
	}
	h := &here{app: app}
	app.OnPopped = func(id string) {
		if id == "here" {
			h.closed()
		}
	}
	app.OnEvent = func(name, value string) {
		if h.event(name, value) {
			return
		}
		if name == "settings" {
			loadUnit(func() { app.Update(screen()); widget() })
			return
		}
		if name == "job" && value == "refresh" {
			// The forecast is refreshed for the last place; the location
			// comes in the background only if the user allowed it all the
			// time (Settings), else the request is refused.
			refreshes++
			updated = time.Now()
			app.Update(screen())
			if pick.chosen != "" {
				return
			}
			var l ui.Location
			app.Go(ui.CapLocationGet, ui.LocationGetArgs{MaxAgeS: 1800, TimeoutS: 20}, &l, func(err error) {
				if err == nil && pick.chosen == "" {
					city, located, why = nearest(l), true, ""
					app.Update(screen())
				}
			})
		}
	}
	app.OnAction = func(e sdk.ActionEvent) {
		if e.Screen == "city" {
			if pick.action(e) {
				follow()
				widget()
			}
			return
		}
		switch e.Action {
		case "refresh":
			follow()
		case "city":
			pick.show()
		case "here":
			h.show()
		case "always":
			app.Go(ui.CapLocationBackground, nil, nil, func(err error) {
				switch {
				case err == nil:
					app.Toast(tr.T("The forecast follows you in the background too"))
				case strings.HasSuffix(err.Error(), ui.ErrLocationWhileInUse):
					app.Toast(tr.T("Allow Weather your location first"))
				default:
					app.Toast(tr.T("Only while you use Weather; Settings › Location can change that"))
				}
			})
		case "share":
			low, high, cond := forecast(city, time.Now())
			text := tr.T("%s today: %s, %s–%s", city, cond, deg(low), deg(high))
			app.Go(ui.CapShareOpen, ui.ShareArgs{Kind: "text", Text: text}, nil, func(err error) {
				if err != nil && !ui.Cancelled(err) {
					app.Toast(tr.T("Cannot share: %s", sdk.Reason(err)))
				}
			})
		}
	}
}
