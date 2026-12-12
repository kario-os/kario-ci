package svc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Shell tells telephonyd's refusals apart by their words, which
// telephonyd (C++) writes itself.
func TestTelephonydRefusals(t *testing.T) {
	paths, _ := filepath.Glob(filepath.Join("..", "telephonyd", "src", "*.cpp"))
	headers, _ := filepath.Glob(filepath.Join("..", "telephonyd", "src", "*.hpp"))
	paths = append(paths, headers...)
	var src strings.Builder
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(raw)
	}
	if src.Len() == 0 {
		t.Fatal("no telephonyd sources")
	}
	for _, s := range []string{TelErrNoSIM, TelErrNoNetwork, TelErrRadioOff, TelErrSIMLocked, TelErrEmergencyOnly, TelErrNoModem, TelErrNoModemManager,
		TelErrUICCNoApplet, TelErrUICCNoChannel, TelErrUICCClosed, TelErrUICCUnavailable} {
		if !strings.Contains(src.String(), `"`+s+`"`) {
			t.Errorf("telephonyd never refuses with %q", s)
		}
	}
}
