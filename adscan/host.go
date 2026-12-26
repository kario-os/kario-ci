package adscan

import "strings"

// Host finds the list's entry a host name is under (the domain or a
// subdomain of it; a domain ending in ".*" under any top-level domain)
// and the domain that matched: what the store's runtime review asks of
// each name an app contacted.
func (l *List) Host(name string) (Entry, string, bool) {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	for _, e := range l.Entries {
		for _, d := range e.Domains {
			if hostUnder(name, d) {
				return e, d, true
			}
		}
	}
	return Entry{}, "", false
}

func hostUnder(name, domain string) bool {
	if stem, wild := strings.CutSuffix(domain, ".*"); wild {
		i := strings.Index("."+name, "."+stem+".")
		if i < 0 {
			return false
		}
		tld := name[i+len(stem)+1:]
		return tld != "" && strings.Trim(tld, "abcdefghijklmnopqrstuvwxyz.") == "" && !strings.HasPrefix(tld, ".")
	}
	return name == domain || strings.HasSuffix(name, "."+domain)
}
