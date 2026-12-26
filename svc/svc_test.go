package svc

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The Shell tells telephonyd's refusals apart by their words, which
// telephonyd (C++) writes itself, and calls its methods by their names.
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
		TelErrUICCNoApplet, TelErrUICCNoChannel, TelErrUICCClosed, TelErrUICCUnavailable, TelErrCallerBusy, TelCallWaitingGet, TelCallWaitingSet} {
		if !strings.Contains(src.String(), `"`+s+`"`) {
			t.Errorf("telephonyd's sources never say %q", s)
		}
	}
}

// telephonyd answers a service in its group only the methods its
// server.cpp lists for it, and tells it only the events listed
// (<service>_calls, <service>_hears): every method and event the
// service's code names by svc's Tel names is there, "subscribe" with any
// event, and a method a service stops calling is struck from its list.
func TestTelephonydCallers(t *testing.T) {
	values := map[string]string{}
	defs, _ := filepath.Glob("*.go")
	for _, d := range defs {
		raw, err := os.ReadFile(d)
		if err != nil || strings.HasSuffix(d, "_test.go") {
			continue
		}
		for _, m := range regexp.MustCompile(`(?m)^\s*(?:const\s+)?(Tel[A-Z]\w*)\s*=\s*"([^"]+)"`).FindAllStringSubmatch(string(raw), -1) {
			values[m[1]] = m[2]
		}
	}
	server, err := os.ReadFile(filepath.Join("..", "telephonyd", "src", "server.cpp"))
	if err != nil {
		t.Fatal(err)
	}
	list := func(name string) []string {
		m := regexp.MustCompile(`(?s)\b` + name + `\[\] = \{(.*?)\};`).FindSubmatch(server)
		if m == nil {
			t.Fatalf("server.cpp has no %s", name)
		}
		var out []string
		for _, s := range regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(m[1], -1) {
			out = append(out, string(s[1]))
		}
		return out
	}
	for service, dir := range map[string]string{
		"smsd":   filepath.Join("..", "programs", "smsd"),
		"nfcd":   filepath.Join("..", "programs", "nfcd"),
		"audiod": filepath.Join("..", "programs", "audiod"),
	} {
		calls, hears := list(service+"_calls"), list(service+"_hears")
		var called, heard []string
		srcs, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range srcs {
			raw, err := os.ReadFile(f)
			if err != nil || strings.HasSuffix(f, "_test.go") {
				continue
			}
			for _, m := range regexp.MustCompile(`\bsvc\.(Tel[A-Z]\w*)`).FindAllStringSubmatch(string(raw), -1) {
				v, ok := values[m[1]]
				switch {
				case !ok, strings.HasPrefix(m[1], "TelErr"):
				case strings.HasPrefix(m[1], "TelEvent"):
					heard = append(heard, v)
				default:
					called = append(called, v)
				}
			}
		}
		if len(heard) > 0 {
			called = append(called, "subscribe")
		}
		for _, c := range []struct {
			what       string
			used, list []string
		}{{"calls", called, calls}, {"hears", heard, hears}} {
			slices.Sort(c.used)
			c.used = slices.Compact(c.used)
			listed := slices.Sorted(slices.Values(c.list))
			if !slices.Equal(c.used, listed) {
				t.Errorf("phone-%s uses %q; server.cpp's %s_%s is %q", service, c.used, service, c.what, listed)
			}
		}
	}
}
