// adlist writes the browser's content blocking (web/blocklist.json) from
// Kario's one list of advertising and tracking SDKs and their servers
// (adscan/list.json, 33-app-guidelines.md §4), and compares that list with
// the sources it names to refresh it from.
//
//	go run ./tools/adlist            rewrite web/blocklist.json (make adlist)
//	go run ./tools/adlist -check     only report whether it is stale
//	go run ./tools/adlist -refresh   fetch the sources, print what to review
//	                                 (make adlist-refresh)
//	go run ./tools/adlist -scan DIR  scan the SDK releases unpacked or
//	                                 downloaded into DIR
//
// A refresh changes nothing: it prints the list's domains a source no
// longer names and the source's domains under an entry's that the list
// lacks. Whoever reviews them edits adscan/list.json, keeping each entry's
// ref, and runs make adlist; adscan's tests fail while web/blocklist.json
// is stale.
//
// A scan takes each file or directory in DIR as one SDK's release and
// looks inside its zip archives (aar, jar, apk, zipped frameworks) and
// gzipped tars. It prints the entries it matches, each with the domains
// and markers it matched (and in how many files) and those it missed,
// then the URL hosts no entry covers and the Java packages no marker
// covers, for a person to review. An entry checked that way records the
// release and what it matched in its "checked".
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/adscan"
)

func main() {
	check := flag.Bool("check", false, "report whether web/blocklist.json is stale instead of writing it")
	refreshing := flag.Bool("refresh", false, "fetch the list's sources and print what to review")
	scan := flag.String("scan", "", "scan each SDK release in `DIR` and print what of the list it matches and misses")
	flag.Parse()
	l := adscan.Default().List()
	if *scan != "" {
		out, err := scanDir(adscan.Default(), *scan)
		if err != nil {
			fail(err)
		}
		fmt.Print(out)
		return
	}
	if *refreshing {
		for _, s := range l.Sources {
			if s.URL == "" {
				continue
			}
			domains, err := fetch(s.URL)
			if err != nil {
				fail(err)
			}
			fmt.Printf("%s (%s), %d domains from %s\n", s.Name, s.Licence, len(domains), s.URL)
			fmt.Print(report(refresh(l, domains)))
		}
		return
	}
	root, err := repoRoot()
	if err != nil {
		fail(err)
	}
	path := filepath.Join(root, "web", "blocklist.json")
	want := l.BrowserJSON()
	if old, _ := os.ReadFile(path); bytes.Equal(old, want) {
		return
	}
	if *check {
		fail(fmt.Errorf("web/blocklist.json is stale (make adlist)"))
	}
	if err := os.WriteFile(path, want, 0o644); err != nil {
		fail(err)
	}
	fmt.Printf("adlist: wrote web/blocklist.json, %d rules\n", len(l.BrowserRules()))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "adlist:", err)
	os.Exit(1)
}

// repoRoot is the directory of kario's go.mod at or above the working one.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && bytes.HasPrefix(raw, []byte("module github.com/kario-os/kario\n")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("not inside the kario repository")
		}
		dir = parent
	}
}

// maxSource bounds a source's download.
const maxSource = 64 << 20

func fetch(url string) ([]string, error) {
	c := &http.Client{Timeout: time.Minute}
	res, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	return parse(io.LimitReader(res.Body, maxSource))
}

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9_-]*[a-z0-9])?\.)+[a-z][a-z0-9-]*[a-z0-9]$`)

// parse reads a domain list: a domain a line, in a hosts file's form
// (0.0.0.0 domain) or an ad blocker's (||domain^), "#" and "!" comments.
func parse(r io.Reader) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.ToLower(strings.TrimSpace(sc.Text()))
		if line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		if f := strings.Fields(line); len(f) == 2 && (f[0] == "0.0.0.0" || f[0] == "127.0.0.1") {
			line = f[1]
		}
		line = strings.TrimSuffix(strings.TrimPrefix(line, "||"), "^")
		if hostRe.MatchString(line) {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

// refresh compares the list with a source's domains: the list's that the
// source has neither as such nor through a subdomain (gone), and the
// source's under the registrable domain of an entry's that the list does
// not cover, by entry (candidates).
func refresh(l *adscan.List, source []string) (gone []string, candidates map[string][]string) {
	under := func(d, p string) bool { return d == p || strings.HasSuffix(d, "."+p) }
	var listed []string
	for _, e := range l.Entries {
		listed = append(listed, e.Domains...)
	}
	candidates = map[string][]string{}
	for _, e := range l.Entries {
		for _, d := range e.Domains {
			if strings.HasSuffix(d, ".*") {
				continue
			}
			if !slices.ContainsFunc(source, func(s string) bool { return under(s, d) }) {
				gone = append(gone, d+" ("+e.Name+")")
			}
			reg := registrable(d)
			for _, s := range source {
				if under(s, reg) && !slices.ContainsFunc(listed, func(p string) bool { return under(s, p) }) && !slices.Contains(candidates[e.Name], s) {
					candidates[e.Name] = append(candidates[e.Name], s)
				}
			}
		}
	}
	return gone, candidates
}

// registrable is a domain's last two labels, three under a country's
// second level (com.cn, co.uk).
func registrable(d string) string {
	labels := strings.Split(d, ".")
	n := 2
	if len(labels) > 2 && len(labels[len(labels)-1]) == 2 && slices.Contains([]string{"com", "net", "org", "gov", "edu", "co", "ac"}, labels[len(labels)-2]) {
		n = 3
	}
	if len(labels) <= n {
		return d
	}
	return strings.Join(labels[len(labels)-n:], ".")
}

func report(gone []string, candidates map[string][]string) string {
	var b strings.Builder
	if len(gone) > 0 {
		b.WriteString("  in the list, not in the source (check they still serve ads or tracking):\n")
		for _, g := range gone {
			b.WriteString("    " + g + "\n")
		}
	}
	if len(candidates) > 0 {
		b.WriteString("  in the source under an entry's domain, not in the list (review; add with the entry's ref):\n")
		for _, name := range slices.Sorted(maps.Keys(candidates)) {
			b.WriteString("    " + name + ": " + strings.Join(candidates[name], ", ") + "\n")
		}
	}
	if b.Len() == 0 {
		b.WriteString("  nothing to review\n")
	}
	return b.String()
}
