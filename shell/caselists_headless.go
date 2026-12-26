package shell

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// What a case adds to the phone (an app, a contact, a file, a pairing)
// reaches the cases after it only where the script means it to, as its
// settings do (casesettings_headless.go): a case that runs to its end
// removes it, or leaves it for the next cases of its part, which remove it
// (partLeaks checks that at the part's end). Where those cases do not run,
// the runner takes it away itself (listsBack).

// keptList is a list of partLook whose items a case adds and the phone
// keeps past its Shell. items has each by what its store knows it by (a
// contact or a device renamed is still the one the run found) with
// partLook's name for it, false where the list cannot be read now (the
// credential class locked, a radio's daemon not answering); drop takes
// one away as the Shell's own way does.
type keptList struct {
	name  string
	items func(c *Core) (map[string]string, bool)
	drop  func(r *Runner, id string) error
}

// keptLists in the order listsBack takes their items away: an app takes
// its grants with it.
var keptLists = []keptList{
	{"apps", func(c *Core) (map[string]string, bool) {
		m := map[string]string{}
		for _, a := range c.apps {
			if a.M.installed {
				m[a.M.ID] = a.M.ID
			}
		}
		return m, true
	}, func(r *Runner, id string) error { return r.pkgUninstall(id) }},
	// The phone's own: a contact of an account's address book is the
	// server's, which the sync would delete there.
	{"contacts", func(c *Core) (map[string]string, bool) {
		m := map[string]string{}
		for _, x := range c.contacts() {
			if x.Book == "" {
				m[x.ID] = x.Name
			}
		}
		return m, true
	}, func(r *Runner, id string) error {
		if err := r.C.contactBook().Delete(id); err != nil {
			return err
		}
		r.C.contactsChanged()
		return nil
	}},
	// Unread while the credential class is locked: what it holds would
	// look added once it opens.
	{"files in Files", func(c *Core) (map[string]string, bool) {
		if c.files.locked {
			return nil, false
		}
		m := map[string]string{}
		for _, f := range c.files.Items {
			m[f.ID] = f.Name
		}
		return m, true
	}, func(r *Runner, id string) error {
		r.C.files.remove(id)
		return nil
	}},
	{"photos and videos", func(c *Core) (map[string]string, bool) {
		if c.media.locked {
			return nil, false
		}
		m := map[string]string{}
		for _, it := range c.media.items {
			m[it.ID] = it.Name
		}
		return m, true
	}, func(r *Runner, id string) error {
		for _, it := range r.C.media.items {
			if it.ID == id {
				r.C.media.remove(it)
				break
			}
		}
		return nil
	}},
	{"VPN profiles", func(c *Core) (map[string]string, bool) {
		m := map[string]string{}
		for _, p := range c.vpn.st.Profiles {
			m[p.ID] = p.Name
		}
		return m, true
	}, func(r *Runner, id string) error {
		c := r.C
		p := c.vpn.profile(id)
		if p == nil {
			return nil
		}
		var err error
		done := false
		c.vpnDisconnect(p.ID, true, func(e error) {
			err, done = e, true
			if e == nil {
				err = c.vpnDelete(p)
			}
		})
		if _, ok := r.waitFor(func(string) bool { return done }, 20000); !ok {
			return errors.New("its tunnel did not go down")
		}
		return err
	}},
	{"known Wi-Fi networks", func(c *Core) (map[string]string, bool) {
		if c.wifi == nil {
			return nil, false
		}
		_, known, _, ok := wifiLook(c.wifi)
		if !ok {
			return nil, false
		}
		m := map[string]string{}
		for _, ssid := range known {
			m[ssid] = ssid
		}
		return m, true
	}, func(r *Runner, ssid string) error {
		if err := r.C.wifi.forget(ssid); err != nil {
			return err
		}
		r.C.netMoved()
		return nil
	}},
	// By address: btLook names each "<name> (<address>)".
	{"Bluetooth pairings", func(c *Core) (map[string]string, bool) {
		if c.bt == nil {
			return nil, false
		}
		_, paired, _, ok := btLook(c.bt)
		if !ok {
			return nil, false
		}
		m := map[string]string{}
		for _, p := range paired {
			if i := strings.LastIndex(p, " ("); i >= 0 && strings.HasSuffix(p, ")") {
				m[p[i+2:len(p)-1]] = p
			}
		}
		return m, true
	}, func(r *Runner, addr string) error {
		c := r.C
		if _, ok := c.settings.BTPhonebook[addr]; ok {
			delete(c.settings.BTPhonebook, addr)
			c.saveSettings()
		}
		return c.bt.forget(addr)
	}},
	// By "<key> <perm>": webGrants names each "<key> <perm> <state>", and
	// a key may hold spaces (perm-set).
	{"web pages' permissions", func(c *Core) (map[string]string, bool) {
		m := map[string]string{}
		for _, g := range webGrants(c) {
			if i := strings.LastIndex(g, " "); i > 0 {
				m[g[:i]] = g
			}
		}
		return m, true
	}, func(r *Runner, id string) error {
		i := strings.LastIndex(id, " ")
		b := r.C.broker
		delete(b.perms[id[:i]], id[i+1:])
		b.save()
		return nil
	}},
}

// runFound is what the phone has in keptLists as the run begins, each
// list's items by ID with partLook's names; a list it cannot read is left
// out, and so is everything without a state directory, where nothing
// outlives the Shell.
func (r *Runner) runFound() map[string]map[string]string {
	if r.C.cfg.StateDir == "" {
		return nil
	}
	out := map[string]map[string]string{}
	for _, l := range keptLists {
		if m, ok := l.items(r.C); ok {
			out[l.name] = m
		}
	}
	return out
}

// listsBack takes away what the phone has in keptLists that the run did
// not find as it began (runLists) where the cases that would take it away
// do not run: a case that did not run to its end (the run stops there;
// with --keep-going the state copy goes back after it instead), and the
// end of a part (of an --only run, whose cases that remove it may be left
// out, or a part that leaves it, which partLeaks has failed). So neither a
// later part nor a later run on the same state directory (the emulator's
// servicepaths, update, full data and data move tests run several on
// /var/lib/phone, each stopping at its first failure) finds what a failed
// case added. A script without parts keeps what its cases leave at its
// end: the emulator's next script there may go on from it (cryptmove-test's
// fill leaves a contact, a photo and a file for the case after the move).
// An item goes only when the run found neither its ID nor its name, nor
// did the boot or the part running by partLook's name (partLeaks): what
// the phone had stays, renamed or made again (a factory reset's demo
// contacts), and so does all of a list the run's start could not read.
func (r *Runner) listsBack(why string) {
	if r.runLists == nil {
		return
	}
	var said []string
	var errs []error
	for _, l := range keptLists {
		found, ok := r.runLists[l.name]
		if !ok {
			continue
		}
		now, ok := l.items(r.C)
		if !ok {
			continue
		}
		names := slices.Collect(maps.Values(found))
		if r.looks != nil {
			names = slices.Concat(names, r.looks.Boot.Lists[l.name], r.looks.Found.Lists[l.name])
		}
		var gone []string
		for _, id := range slices.Sorted(maps.Keys(now)) {
			if _, had := found[id]; had || slices.Contains(names, now[id]) {
				continue
			}
			if err := l.drop(r, id); err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", l.name, now[id], err))
			}
			gone = append(gone, now[id])
		}
		if len(gone) > 0 {
			said = append(said, l.name+" "+strings.Join(gone, ", "))
		}
	}
	if len(said) > 0 {
		fmt.Fprintf(r.Out, "  %s taken away, the run found none of them (%s): %v\n", strings.Join(said, "; "), why, errors.Join(errs...))
	}
}
