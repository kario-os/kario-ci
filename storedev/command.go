package storedev

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/kario-os/kario/pkg"
)

// Usage is the products command's, prog being how it is called.
func Usage(prog string) string {
	return fmt.Sprintf(`usage: %[1]s list [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] [-json | -toml] APP
       %[1]s set [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] APP FILE
FILE is JSON (.json) or TOML (.toml), prices in fen; %[1]s list -toml APP writes one (22-developer-api.md §4.13)`, prog)
}

// storeFlag adds -store to fs (default store, from env, which the help
// names) and returns what reads it once parsed.
func storeFlag(fs *flag.FlagSet, store, env string) func() (string, error) {
	fs.StringVar(&store, "store", store, "the store backend (default "+env+")")
	return func() (string, error) {
		if store == "" {
			return "", fmt.Errorf("-store: the store backend's URL (or %s)", env)
		}
		return store, nil
	}
}

// signer adds to fs the flags that say who signs, at which store (default
// store, from env, which the help names), and returns what reads them
// once parsed.
func signer(fs *flag.FlagSet, store, env string) func() (*Client, error) {
	at := storeFlag(fs, store, env)
	key := fs.String("key", "dev.key", "the developer's signing key (phone-pkg keygen)")
	cert := fs.String("cert", "dev.cert", "the developer's certificate from the store (phone-pkg register), which names them")
	name := fs.String("name", "", "the developer's name, instead of the certificate's")
	return func() (*Client, error) {
		store, err := at()
		if err != nil {
			return nil, err
		}
		dev, err := ReadDeveloper(*key, *cert, *name)
		if err != nil {
			return nil, err
		}
		return &Client{Store: store, Dev: dev}, nil
	}
}

// Command is prog ("kario products", "phone-pkg products") with args:
// list or set an app's products as the developer, at the store -store
// names (default store, from env, which the help names).
func Command(prog string, args []string, store, env string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "list" && args[0] != "set" {
		return errors.New(Usage(prog))
	}
	op := args[0]
	fs := flag.NewFlagSet(prog+" "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, Usage(prog))
		fs.PrintDefaults()
	}
	client := signer(fs, store, env)
	asJSON := fs.Bool("json", false, "list: as a products file in JSON")
	asTOML := fs.Bool("toml", false, "list: as a products file in TOML")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != map[string]int{"list": 1, "set": 2}[op] || op == "set" && (*asJSON || *asTOML) || *asJSON && *asTOML {
		return errors.New(Usage(prog))
	}
	c, err := client()
	if err != nil {
		return err
	}
	app := fs.Arg(0)
	if op == "set" {
		raw, err := os.ReadFile(fs.Arg(1))
		if err != nil {
			return err
		}
		ps, err := ReadProducts(fs.Arg(1), raw, app)
		if err != nil {
			return err
		}
		a, err := c.SetProducts(app, ps)
		if err != nil {
			return err
		}
		Report(stdout, app, a)
		return nil
	}
	a, err := c.Products(app)
	if err != nil {
		return err
	}
	switch {
	case *asJSON:
		err = WriteJSON(stdout, app, a.Products)
	case *asTOML:
		err = WriteTOML(stdout, app, a.Products)
	case len(a.Products) == 0:
		fmt.Fprintf(stdout, "%s has no products at the store\n", app)
	default:
		err = Print(stdout, a.Products)
	}
	for _, p := range a.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", prog, p)
	}
	return err
}

// NoticesUsage is the notices command's, prog being how it is called.
func NoticesUsage(prog string) string {
	return fmt.Sprintf(`usage: %[1]s url set [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] APP HTTPS-URL
       %[1]s url clear [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] APP
       %[1]s url show [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] APP
       %[1]s log [-store URL] [-key dev.key] [-cert dev.cert | -name NAME] [-since N] [-json]
       %[1]s verify [-root FILE|DIR] [-revocations FILE] [NOTICE]
       %[1]s revocations [-store URL] [-root FILE|DIR] [-out revocations.json]
the store posts an app's signed notices to its URL; log lists them with their delivery; verify checks one
your server received (NOTICE a file, - or none stdin) against the store's root and, with -revocations, the
licence keys the store retired, on its revocation list as revocations saves it (22-developer-api.md §4.13)`, prog)
}

const rootUsage = "the store's root: <store>.pub (a key a line, the file phone-storesrv --root-out writes) or a directory of them (default the simulated store's, which kario run's phone trusts)"

// NoticesCommand is prog ("kario notices", "phone-pkg notices") with
// args: set, clear or show an app's notice URL or read the notice log as
// the developer, at the store -store names (default store, from env,
// which the help names); save that store's revocation list; or verify a
// notice offline, read from a file or stdin.
func NoticesCommand(prog string, args []string, store, env string, stdin io.Reader, stdout, stderr io.Writer) error {
	var op string
	switch {
	case len(args) > 1 && args[0] == "url" && slices.Contains([]string{"set", "clear", "show"}, args[1]):
		op, args = "url "+args[1], args[2:]
	case len(args) > 0 && slices.Contains([]string{"log", "verify", "revocations"}, args[0]):
		op, args = args[0], args[1:]
	default:
		return errors.New(NoticesUsage(prog))
	}
	fs := flag.NewFlagSet(prog+" "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, NoticesUsage(prog))
		fs.PrintDefaults()
	}
	switch op {
	case "verify":
		root := fs.String("root", SimRoots(), rootUsage)
		revocations := fs.String("revocations", "", "the store's revocation list, as "+prog+" revocations saves it: a notice signed with a licence key it retired does not verify (default: not checked)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() > 1 {
			return errors.New(NoticesUsage(prog))
		}
		roots, err := ReadRoots(*root)
		if err != nil {
			return err
		}
		var list *pkg.Revocations
		if *revocations != "" {
			if list, err = ReadRevocations(*revocations, roots); err != nil {
				return err
			}
		}
		var raw []byte
		if f := fs.Arg(0); f != "" && f != "-" {
			raw, err = os.ReadFile(f)
		} else {
			raw, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
		}
		if err != nil {
			return err
		}
		warnings, err := VerifyNotice(stdout, raw, roots, list)
		if err != nil {
			return err
		}
		if list == nil {
			warnings = append(warnings, fmt.Sprintf("the licence keys the store retired were not checked: save its revocation list with %s revocations and give it with -revocations", prog))
		}
		for _, p := range warnings {
			fmt.Fprintf(stderr, "%s: warning: %s\n", prog, p)
		}
		return nil
	case "revocations":
		at := storeFlag(fs, store, env)
		root := fs.String("root", SimRoots(), rootUsage)
		out := fs.String("out", "revocations.json", "the file to save it in, for "+prog+" verify -revocations")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New(NoticesUsage(prog))
		}
		store, err := at()
		if err != nil {
			return err
		}
		roots, err := ReadRoots(*root)
		if err != nil {
			return err
		}
		return SaveRevocations(stdout, &Client{Store: store}, roots, *out)
	}
	client := signer(fs, store, env)
	var since *int64
	var asJSON *bool
	if op == "log" {
		since = fs.Int64("since", 0, "the notices after this sequence number (the next a log before printed)")
		asJSON = fs.Bool("json", false, "the notices as the store sends them, every page in one, in JSON")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != map[string]int{"url set": 2, "url clear": 1, "url show": 1, "log": 0}[op] {
		return errors.New(NoticesUsage(prog))
	}
	if op == "url set" && fs.Arg(1) == "" {
		return fmt.Errorf("%s url clear takes the notice URL away", prog)
	}
	c, err := client()
	if err != nil {
		return err
	}
	app := fs.Arg(0)
	switch op {
	case "url set":
		u, err := c.SetNoticeURL(app, fs.Arg(1))
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s: notices go to %s\n", app, u)
	case "url clear":
		if _, err := c.SetNoticeURL(app, ""); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s: no notice URL: the store sends no more notices, those not delivered yet included; they stay in the log (%s log)\n", app, prog)
	case "url show":
		u, err := c.NoticeURL(app)
		if err != nil {
			return err
		}
		if u == "" {
			fmt.Fprintf(stdout, "%s: no notice URL: its notices are in the log only (%s log)\n", app, prog)
		} else {
			fmt.Fprintf(stdout, "%s: notices go to %s\n", app, u)
		}
	case "log":
		l, err := c.Notices(*since)
		if err != nil {
			return err
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(l)
		}
		if len(l.Notices) == 0 {
			fmt.Fprintf(stdout, "no notices after %d\n", *since)
			return nil
		}
		if err := PrintNotices(stdout, l.Notices); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "next: %d (%s log -since %d lists the notices after these)\n", l.Next, prog, l.Next)
	}
	return nil
}
