package netclock

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kario-os/kario/i18n"
	"github.com/kario-os/kario/netclock/netclocktest"
)

func getErr(t *testing.T, url string) error {
	t.Helper()
	resp, err := http.Get(url)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("%s answered", url)
	}
	return err
}

// The clock is behind only when TLS found a certificate not valid yet,
// however the error is wrapped; an expired certificate, one no authority
// signed, a server away, or TLS's words without the error itself are not
// the clock's.
func TestBehind(t *testing.T) {
	early := getErr(t, netclocktest.NotValidYet(t, http.NotFoundHandler()).URL)
	for _, err := range []error{early, fmt.Errorf("network location: %w", early), errors.Join(errors.New("offline"), early)} {
		if !Behind(err) {
			t.Errorf("not the clock: %v", err)
		}
	}
	expired := getErr(t, netclocktest.Server(t, http.NotFoundHandler(), time.Now().Add(-90*24*time.Hour), time.Now().Add(-time.Hour)).URL)
	unknown := getErr(t, netclocktest.Server(t, http.NotFoundHandler(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour)).URL)
	away := httptest.NewServer(http.NotFoundHandler())
	away.Close()
	for _, err := range []error{expired, unknown, getErr(t, away.URL), fmt.Errorf("network location: %v", early), nil} {
		if Behind(err) {
			t.Errorf("the clock: %v", err)
		}
	}
}

// The message follows the process's language, which the Shell changes
// while it runs.
func TestText(t *testing.T) {
	was := i18n.Lang()
	t.Cleanup(func() { i18n.SetLang(was) })
	i18n.SetLang("en")
	en := Text()
	for _, l := range []string{"zh-Hans", "zh-Hant", "es"} {
		i18n.SetLang(l)
		if got := Text(); got == en || got == "" {
			t.Errorf("%s: %q", l, got)
		}
	}
}
