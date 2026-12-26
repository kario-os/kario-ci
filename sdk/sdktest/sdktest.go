// Package sdktest runs an app in a test's own process.
package sdktest

import (
	"log"
	"os"
	"strconv"
	"syscall"
	"testing"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/sdk/internal/clock"
)

// New is sdk.New for an app run in t's process, on a connection whose
// other end, the Shell's, it returns (close-on-exec; the app's end is
// inherited, as the Shell hands it over). New reads the rest of its
// environment (PHONE_APP_ID, PHONE_DATA_DIR) from t's. What an app sets
// for its whole process, which on a phone is its own, comes back when t
// ends, after the cleanups registered after New (those that stop the
// app): the log's prefix, the app's clock (its offset and the time zone
// in force) and TZ, unset again when it was.
func New(t testing.TB) (*sdk.App, *os.File) {
	t.Helper()
	shell := Conn(t)
	a, err := sdk.New()
	if err != nil {
		shell.Close()
		t.Fatal(err)
	}
	return a, shell
}

// Conn is New for a test that runs the app's own main in t's process,
// which calls sdk.New itself: it hands the app its connection
// (PHONE_UI_FD) and returns the Shell's end, and what the app sets for
// its whole process comes back as with New.
func Conn(t testing.TB) *os.File {
	t.Helper()
	prefix, offset, zone := log.Prefix(), clock.Offset.Load(), clock.Zone.Load()
	tz, set := os.LookupEnv("TZ")
	t.Cleanup(func() {
		log.SetPrefix(prefix)
		clock.Offset.Store(offset)
		clock.Zone.Store(zone)
		if set {
			_ = os.Setenv("TZ", tz)
		} else {
			_ = os.Unsetenv("TZ")
		}
	})
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.CloseOnExec(fds[1])
	shell := os.NewFile(uintptr(fds[1]), "shell")
	t.Setenv("PHONE_UI_FD", strconv.Itoa(fds[0]))
	return shell
}
