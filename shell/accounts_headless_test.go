package shell

import (
	"io"
	"strings"
	"testing"

	"github.com/kario-os/kario/ui"
)

// Account IDs come from a sequence the phone never reuses. In the whole
// script in one Shell (UPDATE=1, SELFTEST_PARTS=0) #part store's paid app
// case signs an account in and out before #part carddav, whose cases
// named theirs acct:a1 and a2/b1 and failed there on a2 (2026-12-14).
// {account <user>} in at and carddav-contact is the ID of the account
// signed in as user, whatever number it got.
func TestAccountByUserName(t *testing.T) {
	c := snapCore(t)
	c.accountState()
	c.accounts.file.Seq = 3
	c.accounts.file.Accounts = []*accountRecord{
		{ID: "a2", Kind: ui.AccountKario, User: "bob@kario.test"},
		{ID: "a3", Kind: ui.AccountKario, User: "Alice@kario.test", Books: []*bookRecord{{ID: "b1", On: true}, {ID: "b2"}}},
	}
	r := &Runner{C: c, Out: io.Discard}
	for _, s := range []struct{ text, want string }{
		{"com.phone.settings/acct:{account alice@kario.test}", "com.phone.settings/acct:a3"},
		{"Lei | {account alice@kario.test}/b2 8000", "Lei | a3/b2 8000"},
		{"{account bob@kario.test} {account alice@kario.test}", "a2 a3"},
		{"Lei | lei@kario.test", "Lei | lei@kario.test"},
	} {
		if got, err := r.accountIDs(s.text); got != s.want || err != nil {
			t.Errorf("%q: %q, %v; want %q", s.text, got, err, s.want)
		}
	}
	for _, s := range []struct{ text, want string }{
		{"acct:{account carol@kario.test}", "the accounts signed in as carol@kario.test: [], want one"},
		{"acct:{account alice@kario.test", "without its }"},
	} {
		if _, err := r.accountIDs(s.text); err == nil || !strings.Contains(err.Error(), s.want) {
			t.Errorf("%q: %v, want %q", s.text, err, s.want)
		}
	}

	if err := r.step("at", "com.phone.settings/acct:{account alice@kario.test} 50"); err == nil ||
		!strings.HasPrefix(err.Error(), "at com.phone.settings/acct:a3: the screen is ") {
		t.Errorf("at, the screen elsewhere: %v", err)
	}
	if err := r.step("at", "com.phone.settings/acct:{account carol@kario.test} 50"); err == nil ||
		!strings.Contains(err.Error(), "signed in as carol@kario.test") {
		t.Errorf("at, no such account: %v", err)
	}

	if _, err := c.contactBook().Save(ui.Contact{Name: "Lei", Number: "13912340000", Book: "a3/b1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.step("carddav-contact", "Lei | {account alice@kario.test}/b1 50"); err != nil {
		t.Error(err)
	}
	if err := r.step("carddav-contact", "Lei | {account bob@kario.test}/b1 50"); err == nil || !strings.Contains(err.Error(), "a3/b1") {
		t.Errorf("carddav-contact, another account's book: %v", err)
	}
}
