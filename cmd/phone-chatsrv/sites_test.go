package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The sample sites' pages: each its own number, its records in its
// script, ready in its title once they are made; ?items= sets how many,
// within bounds; no site 0 or 10.
func TestWebTestSites(t *testing.T) {
	mux := http.NewServeMux()
	webTest(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	get := func(path string) (int, string) {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	for _, tc := range []struct {
		path, want string
	}{
		{"/web-test/site/1/", "var site = 1, n = 150000, items = [];"},
		{"/web-test/site/5/", "var site = 5, n = 150000, items = [];"},
		{"/web-test/site/3/?items=20", "var site = 3, n = 20, items = [];"},
	} {
		code, page := get(tc.path)
		if code != http.StatusOK || !strings.Contains(page, tc.want) {
			t.Errorf("%s: %d, lacks %q:\n%s", tc.path, code, tc.want, page)
			continue
		}
		site := strings.TrimSuffix(strings.TrimPrefix(strings.Split(tc.path, "?")[0], "/web-test/site/"), "/")
		for _, want := range []string{"<title>Sample site " + site + "</title>", "% 100000 / 100", "i % 13",
			"document.title = 'Sample site ' + site + ' · ready';"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q", tc.path, want)
			}
		}
		if strings.Index(page, "document.title =") < strings.Index(page, "items.push(") {
			t.Errorf("%s says it is ready before it made its records", tc.path)
		}
	}
	for _, path := range []string{"/web-test/site/0/", "/web-test/site/10/", "/web-test/site/x/", "/web-test/site/2/?items=-1",
		"/web-test/site/2/?items=2000000", "/web-test/site/2/?items=many"} {
		if code, _ := get(path); code == http.StatusOK {
			t.Errorf("%s: %d, want an error", path, code)
		}
	}
}
