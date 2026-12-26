package storedev

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kario-os/kario/licence"
)

// file is a products file: the app it is for ("" any) and its products.
type file struct {
	App      string            `json:"app,omitempty"`
	Products []licence.Product `json:"products"`
}

// ReadProducts reads the products file name for app: JSON (.json, the
// file's object or the products' list alone) or TOML (.toml, readTOML),
// prices in fen. A product naming no app is app's; a file or a product
// naming another app, an unknown key and an empty list are errors.
func ReadProducts(name string, raw []byte, app string) ([]licence.Product, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var f file
	var err error
	switch strings.ToLower(filepath.Ext(name)) {
	case ".toml":
		f, err = readTOML(raw)
	case ".json":
		f, err = readJSON(raw)
	default:
		return nil, fmt.Errorf("%s: a products file is .toml or .json", name)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if f.App != "" && f.App != app {
		return nil, fmt.Errorf("%s is %s's products, not %s's", name, f.App, app)
	}
	if len(f.Products) == 0 {
		return nil, fmt.Errorf("%s has no products (the store would take all of %s's off sale)", name, app)
	}
	for i := range f.Products {
		p := &f.Products[i]
		switch {
		case p.App == "":
			p.App = app
		case p.App != app:
			return nil, fmt.Errorf("%s: product %d (%q) is %s's, not %s's", name, i+1, p.ID, p.App, app)
		}
	}
	return f.Products, nil
}

func readJSON(raw []byte) (file, error) {
	var f file
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var err error
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
		err = d.Decode(&f.Products)
	} else {
		err = d.Decode(&f)
	}
	if err == nil && d.More() {
		err = errors.New("more after the products")
	}
	return f, err
}

// WriteJSON writes app's products as a products file in JSON.
func WriteJSON(w io.Writer, app string, ps []licence.Product) error {
	if ps == nil {
		ps = []licence.Product{}
	}
	raw, err := json.MarshalIndent(file{App: app, Products: ps}, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}

// WriteTOML writes app's products as a products file in TOML, which
// ReadProducts reads back.
func WriteTOML(w io.Writer, app string, ps []licence.Product) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# The products of %s, prices in fen (600 is \u00a56.00).\napp = %s\n", app, tomlString(app))
	for _, p := range ps {
		b.WriteString("\n[[products]]\n")
		if p.ID != "" {
			fmt.Fprintf(&b, "id = %s\n", tomlString(p.ID))
		}
		fmt.Fprintf(&b, "kind = %s\n", tomlString(p.Kind))
		if p.Title != "" {
			fmt.Fprintf(&b, "title = %s\n", tomlString(p.Title))
		}
		if p.Description != "" {
			fmt.Fprintf(&b, "description = %s\n", tomlString(p.Description))
		}
		fmt.Fprintf(&b, "price = %d  # %s\n", p.Price, licence.Yuan(p.Price))
		if p.Period != 0 {
			fmt.Fprintf(&b, "period_days = %d\n", p.Period)
		}
		for _, l := range slices.Sorted(maps.Keys(p.Locales)) {
			t := p.Locales[l]
			fmt.Fprintf(&b, "\n[products.locales.%s]\n", tomlKey(l))
			if t.Title != "" {
				fmt.Fprintf(&b, "title = %s\n", tomlString(t.Title))
			}
			if t.Description != "" {
				fmt.Fprintf(&b, "description = %s\n", tomlString(t.Description))
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func tomlKey(k string) string {
	for i := 0; i < len(k); i++ {
		if !bareKey(k[i]) {
			return tomlString(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
