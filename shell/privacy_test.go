package shell

import (
	"io"
	"log"
	"strings"
	"testing"

	"github.com/kario-os/kario/pkg"
)

// The installer applies the store's privacy label check (ui.CheckPrivacy):
// none passes, one that leaves out a permission's data does not.
func TestInstallPrivacyLabel(t *testing.T) {
	c := &Core{log: log.New(io.Discard, "", 0)}
	pack := func(privacy string) *pkg.Package {
		m := `{"id":"com.example.maps","name":"N","exec":"app","permissions":["net","location"],"purposes":{"location":"Nearby places"}` + privacy + `}`
		return &pkg.Package{Manifest: []byte(m), Files: []pkg.File{{Path: "app", Mode: 0o755}}}
	}
	for _, ok := range []string{"", `,"privacy":{"collects":[{"data":"location","use":["app"],"linked":true}]}`, `,"privacy":{"local":["location"]}`} {
		if _, err := c.checkPackage(pack(ok)); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	if _, err := c.checkPackage(pack(`,"privacy":{}`)); err == nil || !strings.Contains(err.Error(), `"location" permission opens location`) {
		t.Errorf("a label without location: %v", err)
	}
	// No third-party advertising or tracking (33-app-guidelines.md §4).
	for _, c2 := range []struct{ label, want string }{
		{`,"privacy":{"collects":[{"data":"location","use":["app","ads"]}]}`, `use "ads": third-party advertising is not allowed`},
		{`,"privacy":{"local":["location"],"collects":[{"data":"identifiers","use":["analytics"],"linked":true,"shared":true}]}`, "track the user across apps"},
	} {
		if _, err := c.checkPackage(pack(c2.label)); err == nil || !strings.Contains(err.Error(), c2.want) || !strings.Contains(err.Error(), "§4") {
			t.Errorf("%s installed: %v", c2.label, err)
		}
	}
}
