package svc

import (
	"net"
	"testing"
)

// The URL of a server on the phone's loopback, as an app in a namespace of
// its own gets it, names the service address, the same port and path;
// any other URL is as it was.
func TestAppURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:8791":         "http://100.115.91.1:8791",
		"http://localhost:8793/v1/apps": "http://100.115.91.1:8793/v1/apps",
		"http://[::1]:8790":             "http://100.115.91.1:8790",
		"http://127.0.0.1/x":            "http://100.115.91.1/x",
		"https://store.example.com":     "https://store.example.com",
		"http://192.0.2.7:80":           "http://192.0.2.7:80",
		"":                              "",
	} {
		if got := AppURL(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

// A stand-in told to listen on the loopback listens on the service
// address with the switch on, before any link has it; with the switch
// off, or told another address, where it was told.
func TestListen(t *testing.T) {
	for _, c := range []struct {
		addr string
		on   bool
		want string
	}{
		{"127.0.0.1:0", true, ServiceAddr},
		{"localhost:0", true, ServiceAddr},
		{"127.0.0.1:0", false, "127.0.0.1"},
		{"0.0.0.0:0", true, "0.0.0.0"},
	} {
		ln, err := ListenFor(c.addr, c.on)
		if err != nil {
			t.Errorf("%s (on %v): %v", c.addr, c.on, err)
			continue
		}
		if a := ln.Addr().(*net.TCPAddr); a.IP.String() != c.want && !(c.want == "0.0.0.0" && a.IP.IsUnspecified()) || a.Port == 0 {
			t.Errorf("%s (on %v): listening on %v, want %s", c.addr, c.on, a, c.want)
		}
		ln.Close()
	}
}
