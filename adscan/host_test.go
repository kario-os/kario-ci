package adscan

import "testing"

// A host is on the list when it is a listed domain or under one, any
// top-level domain standing for a wildcard's; a name that only contains a
// domain is not.
func TestHost(t *testing.T) {
	l := Default().List()
	for name, want := range map[string]string{
		"pangolin-sdk-toutiao.com":             "pangolin-sdk-toutiao.com",
		"api-access.pangolin-sdk-toutiao.com":  "pangolin-sdk-toutiao.com",
		"API.Pangolin-SDK-Toutiao.com.":        "pangolin-sdk-toutiao.com",
		"adservice.google.com.hk":              "adservice.google.*",
		"x.adservice.google.de":                "adservice.google.*",
		"notpangolin-sdk-toutiao.com":          "",
		"pangolin-sdk-toutiao.com.example.org": "",
		"adservice.google.":                    "",
		"adservice.google.c0m":                 "",
		"example.com":                          "",
	} {
		e, match, ok := l.Host(name)
		if ok != (want != "") || match != want {
			t.Errorf("%s: %v %q (%s), want %q", name, ok, match, e.Name, want)
		}
	}
}
