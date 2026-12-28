package shell

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/kario-os/kario/account/accounttest"
	"github.com/kario-os/kario/caldav"
	caltest "github.com/kario-os/kario/caldav/davtest"
	"github.com/kario-os/kario/carddav/davtest"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
)

// The contacts accounts' selftest steps (headless.go): a CardDAV and CalDAV
// server in the Shell's process (packages carddav/davtest and
// caldav/davtest, on 127.0.0.1) as the product's Kario account server,
// with its sign-in with a code (package account/accounttest), another
// device's edits on it, and the network the sync sees.

type carddavSim struct {
	srv   *davtest.Server
	cal   *caltest.Server
	auth  *accounttest.Server
	ts    *httptest.Server
	saved string
	// theft: the anti-theft lock's API at the same address
	// (reset_headless.go).
	theft http.Handler
}

// devicePasswords lets the passwords the sign-in made for the phone (auth)
// in where the user's password is (the DAV servers', the anti-theft
// lock's), as the real server takes all of an account's app passwords.
func devicePasswords(auth *accounttest.Server, user, pass string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); ok && strings.EqualFold(u, user) && auth.Check(u, p) {
			r = r.Clone(r.Context())
			r.SetBasicAuth(user, pass)
		}
		h.ServeHTTP(w, r)
	})
}

// accountSim is the Kario account server on one address as the Shell sees
// it: the calendar's requests (its paths, and a PROPFIND asking for
// calendar-home-set, which CalDAV's discovery sends) to the CalDAV server,
// the rest to the CardDAV one.
func accountSim(card, cal http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/caldav" || strings.HasPrefix(r.URL.Path, caltest.Home) {
			cal.ServeHTTP(w, r)
			return
		}
		if r.Method == "PROPFIND" {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte("calendar-home-set")) {
				cal.ServeHTTP(w, r)
				return
			}
		}
		card.ServeHTTP(w, r)
	})
}

// simCard is the server's card at the start: a contact with what the
// phone does not show, a photo that is no picture, an e-mail address and
// a group (CATEGORIES).
const simCard = "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:kario-selftest-lei\r\nFN:\u4e91\u7aef\u674e\u96f7\r\nN:\u674e;\u96f7;;;\r\n" +
	"TEL;TYPE=CELL:+86 139 1234 0000\r\nEMAIL;TYPE=INTERNET:lei@kario.test\r\nPHOTO;ENCODING=b;TYPE=JPEG:/9j/4AAQSkZJRgABAQAAAQABAAD\r\n" +
	"CATEGORIES:\u540c\u4e8b\r\nX-KARIO-SELFTEST:keep\r\nEND:VCARD\r\n"

func (r *Runner) accountStep(cmd, arg string) error {
	c := r.C
	a := &c.accounts
	arg = strings.TrimSpace(arg)
	if cmd != "carddav-server" && cmd != "carddav-contact" && cmd != "carddav-group" && a.sim == nil {
		return errors.New("no carddav-server")
	}
	if strings.HasPrefix(cmd, "account-") {
		return r.accountCodeStep(cmd, arg)
	}
	switch cmd {
	case "carddav-server":
		roots := filepath.Join(c.cfg.RunDir, svc.AccountRoots, accounttest.Service+".pub")
		if a.sim != nil {
			a.sim.ts.Close()
			c.cfg.AccountURL = a.sim.saved
			a.sim = nil
			_ = os.Remove(roots)
		}
		if arg == "off" {
			return nil
		}
		f := strings.Fields(arg)
		if len(f) != 2 {
			return fmt.Errorf("usage: carddav-server <user> <password> | off")
		}
		srv := davtest.New(f[0], f[1])
		srv.Put("lei.vcf", []byte(simCard))
		cal := caltest.New(f[0], f[1])
		auth := accounttest.New()
		auth.AddAccount(f[0], 0)
		auth.CodeInterval = 0
		sim := &carddavSim{srv: srv, cal: cal, auth: auth, saved: c.cfg.AccountURL}
		dav := accountSim(srv, cal)
		rest := devicePasswords(auth, f[0], f[1], http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if h := sim.theft; h != nil && strings.HasPrefix(req.URL.Path, "/v1/antitheft/") {
				h.ServeHTTP(w, req)
				return
			}
			dav.ServeHTTP(w, req)
		}))
		sim.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/v1/auth/") {
				auth.ServeHTTP(w, req)
				return
			}
			rest.ServeHTTP(w, req)
		}))
		a.sim = sim
		c.cfg.AccountURL = a.sim.ts.URL
		// The simulated store (phone-storesrv --account-roots) trusts the
		// account server's assertions by its root there.
		if c.cfg.RunDir != "" {
			if err := os.MkdirAll(filepath.Dir(roots), 0o755); err != nil {
				return err
			}
			if err := statefile.Write(roots, []byte(auth.AssertRoots()[accounttest.Service].String()), 0o644); err != nil {
				return err
			}
		}
	case "carddav-book":
		name, display, ok := strings.Cut(arg, " ")
		if !ok {
			return fmt.Errorf("usage: carddav-book <name> <displayname>")
		}
		a.sim.srv.AddBook(name, strings.TrimSpace(display))
	case "carddav-card":
		book, rest := simBook(arg)
		name, text, ok := strings.Cut(rest, " ")
		if !ok {
			return fmt.Errorf("usage: carddav-card [@<book>] <name> <vCard, \\n between lines>")
		}
		a.sim.srv.PutIn(book, name, []byte(strings.ReplaceAll(text, `\n`, "\r\n")+"\r\n"))
	case "carddav-has":
		book, rest := simBook(arg)
		rest, ms := lastNum(rest, 8000)
		i := strings.LastIndexByte(rest, ' ')
		if i < 0 || (rest[i+1:] != "present" && rest[i+1:] != "absent") {
			return fmt.Errorf("usage: carddav-has [@<book>] <text, \\n a line break> present|absent [ms]")
		}
		text, want := strings.TrimSpace(rest[:i]), rest[i+1:] == "present"
		t := strings.ReplaceAll(text, `\n`, "\r\n")
		if _, ok := r.waitFor(func(string) bool { _, ok := a.sim.srv.FindIn(book, t); return ok == want }, ms); !ok {
			return fmt.Errorf("the server's cards: %q present is %v", text, !want)
		}
	case "caldav-event":
		name, text, ok := strings.Cut(arg, " ")
		if !ok {
			return fmt.Errorf("usage: caldav-event <name> <iCalendar, \\n between lines>")
		}
		a.sim.cal.Put(name, []byte(strings.ReplaceAll(text, `\n`, "\r\n")+"\r\n"))
	case "caldav-delete":
		if !a.sim.cal.Delete(arg) {
			return fmt.Errorf("the calendar has no %s", arg)
		}
	case "caldav-has":
		rest, ms := lastNum(arg, 8000)
		i := strings.LastIndexByte(rest, ' ')
		if i < 0 || (rest[i+1:] != "present" && rest[i+1:] != "absent") {
			return fmt.Errorf("usage: caldav-has <text> present|absent [ms]")
		}
		text, want := strings.TrimSpace(rest[:i]), rest[i+1:] == "present"
		if _, ok := r.waitFor(func(string) bool { _, ok := a.sim.cal.Find(text); return ok == want }, ms); !ok {
			return fmt.Errorf("the server's calendar: %q present is %v", text, !want)
		}
	case "caldav-schedule":
		if arg != "on" && arg != "off" {
			return fmt.Errorf("usage: caldav-schedule on|off")
		}
		a.sim.cal.Lock()
		a.sim.cal.Schedule = arg == "on"
		a.sim.cal.Unlock()
	case "caldav-invite":
		name, text, ok := strings.Cut(arg, " ")
		if !ok {
			return fmt.Errorf("usage: caldav-invite <name> <iCalendar, \\n between lines>")
		}
		a.sim.cal.Invite(name, []byte(strings.ReplaceAll(text, `\n`, "\r\n")+"\r\n"))
	case "caldav-reply":
		f := strings.Fields(arg)
		if len(f) != 3 {
			return fmt.Errorf("usage: caldav-reply <text> <address> <PARTSTAT>")
		}
		name, ok := a.sim.cal.Find(f[0])
		if !ok || !a.sim.cal.Reply(caldav.UID(a.sim.cal.Object(name)), f[1], f[2]) {
			return fmt.Errorf("the calendar has no invitation holding %s with %s", f[0], f[1])
		}
	case "caldav-sent":
		text, ms := lastNum(arg, 8000)
		text = strings.TrimSpace(text)
		if _, ok := r.waitFor(func(string) bool {
			return slices.ContainsFunc(a.sim.cal.SentLog(), func(l string) bool { return strings.Contains(l, text) })
		}, ms); !ok {
			return fmt.Errorf("the scheduling server sent no %q: %v", text, a.sim.cal.SentLog())
		}
	case "caldav-inbox":
		rest, ms := lastNum(arg, 8000)
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil {
			return fmt.Errorf("usage: caldav-inbox <n> [ms]")
		}
		if _, ok := r.waitFor(func(string) bool { return a.sim.cal.InboxLen() == n }, ms); !ok {
			return fmt.Errorf("the scheduling inbox holds %d messages, not %d", a.sim.cal.InboxLen(), n)
		}
	case "carddav-net":
		switch arg {
		case "real":
			a.net = nil
		case "offline", "wifi", "mobile":
			online, metered := arg != "offline", arg == "mobile"
			a.net = func(then func(bool, bool)) { then(online, metered) }
		default:
			return fmt.Errorf("usage: carddav-net offline|wifi|mobile|real")
		}
		// As the network's events tell the Shell (netwatch.go).
		c.accountsNetChanged()
	case "carddav-contact":
		put, err := r.accountIDs(arg)
		if err != nil {
			return err
		}
		rest, ms := lastNum(put, 8000)
		name, text, _ := strings.Cut(rest, "|")
		name, text = strings.TrimSpace(name), strings.TrimSpace(text)
		var got string
		if _, ok := r.waitFor(func(string) bool {
			got = "none"
			for _, x := range c.contacts() {
				if x.Name == name {
					got = contactLines(x) + "\n" + x.Book
					return text != "absent" && strings.Contains(got, text)
				}
			}
			return text == "absent"
		}, ms); !ok {
			return fmt.Errorf("the phone's contact %q: %s", name, got)
		}
	case "carddav-group":
		rest, ms := lastNum(arg, 8000)
		name, want, _ := strings.Cut(rest, "|")
		name, want = strings.TrimSpace(name), strings.TrimSpace(want)
		var got string
		if _, ok := r.waitFor(func(string) bool {
			g, ok := c.contactBook().GroupNamed(name)
			if !ok {
				got = "absent"
				return want == "absent"
			}
			var names []string
			for _, id := range g.Members {
				if x, ok := c.contactBook().Get(id); ok {
					names = append(names, x.Name)
				}
			}
			slices.Sort(names)
			got = strings.Join(names, ",")
			return got == want
		}, ms); !ok {
			return fmt.Errorf("the phone's group %q: %s", name, got)
		}
	}
	return nil
}

// accountCodeStep is the sign-in with a code's steps: the code from the
// account's mailbox typed, and the passwords the server made for phones,
// one revoked as the account's page signs a phone out.
func (r *Runner) accountCodeStep(cmd, arg string) error {
	auth := r.C.accounts.sim.auth
	switch cmd {
	case "account-code":
		code := auth.LastCode(r.C.accounts.sim.srv.User)
		if code == "" {
			return errors.New("no code was sent")
		}
		f := strings.Fields(arg)
		if slices.Contains(f, "wrong") {
			code = map[bool]string{true: "111111", false: "000000"}[code == "000000"]
		}
		if !slices.Contains(f, "keypad") {
			return r.step("type", code)
		}
		for _, d := range code {
			if err := r.step("touch", "tap key "+string(d)); err != nil {
				return err
			}
		}
		return nil
	case "account-device":
		want, ms := lastNum(arg, 8000)
		if want != "active" && want != "revoked" && want != "none" {
			return errors.New("usage: account-device active|revoked|none [ms]")
		}
		got := ""
		if _, ok := r.waitFor(func(string) bool {
			devs := auth.Devices()
			switch {
			case len(devs) == 0:
				got = "none"
			case devs[len(devs)-1].Revoked:
				got = "revoked"
			default:
				got = "active"
			}
			return got == want
		}, ms); !ok {
			return fmt.Errorf("the server's last password for a phone is %s, not %s", got, want)
		}
		if want == "active" {
			d := auth.Devices()
			fmt.Fprintf(r.Out, "PHONE-ACCOUNT: the server made the phone a password named %q\n", d[len(d)-1].Name)
		}
	case "account-revoke":
		d := auth.Devices()
		if len(d) == 0 || !auth.Revoke(d[len(d)-1].ID) {
			return errors.New("no password of a phone to revoke")
		}
	}
	return nil
}

// accountRef begins a step's reference to an account by its user name
// ({account alice@kario.test}).
const accountRef = "{account "

// accountIDs is text with each {account <user>} put in as the ID of the
// account signed in as user, as Settings lists it: IDs come from a
// sequence the phone never reuses, so the one a case's sign-in gets
// depends on how many the cases before it in the same Shell made (the
// whole script in one Shell, the emulator's --parts).
func (r *Runner) accountIDs(text string) (string, error) {
	for {
		i := strings.Index(text, accountRef)
		if i < 0 {
			return text, nil
		}
		n := strings.IndexByte(text[i:], '}')
		if n < 0 {
			return "", fmt.Errorf("%q: %s<user>} without its }", text, accountRef)
		}
		user := strings.TrimSpace(text[i+len(accountRef) : i+n])
		var ids []string
		for _, a := range r.C.accountState().Accounts {
			if strings.EqualFold(a.User, user) {
				ids = append(ids, a.ID)
			}
		}
		if len(ids) != 1 {
			return "", fmt.Errorf("the accounts signed in as %s: %v, want one", user, ids)
		}
		text = text[:i] + ids[0] + text[i+n+1:]
	}
}

// simBook is the book a step names first (@<book>), MainBook without, and
// the rest of the step.
func simBook(arg string) (book, rest string) {
	if name, more, ok := strings.Cut(arg, " "); ok && strings.HasPrefix(name, "@") {
		return name[1:], strings.TrimSpace(more)
	}
	return davtest.MainBook, arg
}
