// Package clock is the app's clock that package sdk keeps for the whole
// process (sdk.Now, sdk.Zone), here so that package sdktest can put it
// back after a test that ran an app in its own process.
package clock

import (
	"sync/atomic"
	"time"
)

var (
	// Offset is sdk's clockOffset.
	Offset atomic.Int64
	// Zone is sdk's zone.
	Zone atomic.Pointer[time.Location]
)
