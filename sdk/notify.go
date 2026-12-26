package sdk

import "github.com/kario-os/kario/ui"

// CancelNotifs takes back the app's notifications (notify.cancel@2,
// 22-developer-api.md §4.4): with ID the scheduled one and the one in the
// notification centre with that ID; with Thread those of the conversation
// in the centre, the ones its pushes with that thread showed included
// (ui.Notification.Thread for its own); with All every one. done (nil when
// the result does not matter) gets how many went, on the dispatch
// goroutine. A system before platform level 2 (Platform) answers "unknown
// capability" and leaves them all.
func (a *App) CancelNotifs(args ui.NotifyCancel2Args, done func(ui.NotifyCancelled, error)) {
	var res ui.NotifyCancelled
	a.Go(ui.CapNotifyCancel2, args, &res, func(err error) {
		if done != nil {
			done(res, err)
		}
	})
}
