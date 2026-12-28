// Sample Sites, small web apps: each shows a page of the sample server
// (phone-chatsrv's /web-test/site/<n>/) in the system's web view, as a
// shop's or a forum's app made of web pages does. One program, a manifest
// a site (com.example.site<n>, manifests/): the device's switching run
// (stress-boot.sh with phone.stress-script=webswitch) opens them in turn,
// so that frozen apps with their pages pile up in the background. Not
// among the system's apps: that run loads their manifests with
// phone-shell --extra-apps.
package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

const idPrefix = "com.example.site"

func main() {
	app, err := sdk.New()
	if err != nil {
		log.Fatal(err)
	}
	n, err := siteOf(app.ID)
	if err != nil {
		log.Fatal(err)
	}
	app.OnStart = func(string) { app.Reset(screen(n, os.Getenv(ui.EnvChatServer))) }
	if err := app.Run(); err != nil {
		log.Print(err)
	}
}

// siteOf is the site of the app com.example.site<n>, 1 to 9.
func siteOf(id string) (int, error) {
	rest, ok := strings.CutPrefix(id, idPrefix)
	n, err := strconv.Atoi(rest)
	if !ok || err != nil || n < 1 || n > 9 || rest != strconv.Itoa(n) {
		return 0, fmt.Errorf("%q is not a sample site's app (%s1 to %s9)", id, idPrefix, idPrefix)
	}
	return n, nil
}

// screen is site n's page at the sample server, or why there is none.
func screen(n int, server string) ui.Screen {
	s := ui.Screen{ID: "main", Title: tr.T("Sample site %d", n)}
	if server == "" {
		s.Body = []ui.Node{{Kind: ui.KindText, Text: tr.T("No sample server: the system did not say where it is")}}
		return s
	}
	s.Focus = "page"
	s.Body = []ui.Node{{Kind: ui.KindWeb, ID: "page", Src: fmt.Sprintf("%s/web-test/site/%d/", strings.TrimSuffix(server, "/"), n),
		A11yLabel: s.Title}}
	return s
}
