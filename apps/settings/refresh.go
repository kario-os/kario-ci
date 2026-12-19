package main

import (
	"time"

	"github.com/kario-os/kario/sdk"
)

// refresher reloads pages every 2 seconds while one of them is open: a
// field of the app, so each app has its own and one at most. Started as a
// page opens, it stops at the first tick that finds none open; the app's
// loop arms each next tick, so the ticks also end with the app.
type refresher struct{ on bool }

// start begins the ticks unless they run: open says whether a page they
// refresh is open, reload refreshes them.
func (r *refresher) start(a *sdk.App, open func() bool, reload func()) {
	if a == nil || r.on {
		return
	}
	r.on = true
	var tick func()
	tick = func() {
		time.AfterFunc(2*time.Second, func() {
			a.Post(func() {
				if !open() {
					r.on = false
					return
				}
				reload()
				tick()
			})
		})
	}
	tick()
}
