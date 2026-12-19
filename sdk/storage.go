package sdk

import (
	"errors"
	"strings"
	"syscall"

	"github.com/kario-os/kario/ui"
)

// StorageFull: err is a write that failed for want of space on the phone
// (ENOSPC, or EDQUOT under a quota), not a fault of the app's: the app's
// own, or one the system made for it and refused with that error's text
// (a capability such as contacts.save or sms.draft, its *CallError).
func StorageFull(err error) bool {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return true
	}
	var c *CallError
	if !errors.As(err, &c) {
		return false
	}
	reason := strings.ToLower(c.Reason)
	return strings.Contains(reason, syscall.ENOSPC.Error()) || strings.Contains(reason, syscall.EDQUOT.Error())
}

// TellStorageFull has the system tell the user that what the app was saving
// did not fit (storage.full, 22-developer-api.md §4.14): its own dialog over
// the app in front, at most once a minute, with a way to Settings › Storage.
// Show Text where the app would have shown the error (it is in the user's
// language); Shown says the dialog said it already. Call it when
// StorageFull(err), and keep what was not saved to try again. It blocks, as
// Call does.
func (a *App) TellStorageFull() (ui.StorageFullRes, error) {
	var res ui.StorageFullRes
	err := a.Call(ui.CapStorageFull, struct{}{}, &res)
	return res, err
}
