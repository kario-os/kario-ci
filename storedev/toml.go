package storedev

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kario-os/kario/licence"
)

// readTOML reads a products file in TOML, the part of it such a file
// needs: comments, an "app" key before the tables, a [[products]] table
// for each product, of the keys of a licence.Product with string and
// integer values, and [products.locales.LANG] tables under it (or
// locales.LANG.title keys in it). A string is basic ("...", with TOML's
// escapes) or literal ('...') on one line; an integer is decimal, with _
// between digits. Anything else, a key set twice included, is an error
// naming its line.
func readTOML(raw []byte) (file, error) {
	var f file
	if !utf8.Valid(raw) {
		return f, errors.New("not UTF-8")
	}
	var (
		p      *licence.Product
		locale string
		set    = map[string]bool{}
	)
	for n, text := range strings.Split(string(raw), "\n") {
		l := &tomlLine{s: strings.TrimSuffix(text, "\r")}
		err := func() error {
			if l.end() {
				return nil
			}
			if l.eat('[') {
				array := l.eat('[')
				keys, err := l.keys()
				if err != nil {
					return err
				}
				if !l.eat(']') || array && !l.eat(']') || !l.end() {
					return errors.New("a table header is [[products]] or [products.locales.LANG]")
				}
				switch path := strings.Join(keys, "."); {
				case array && path == "products":
					f.Products = append(f.Products, licence.Product{})
					p, locale, set = &f.Products[len(f.Products)-1], "", map[string]bool{}
				case !array && len(keys) == 3 && keys[0] == "products" && keys[1] == "locales":
					if p == nil {
						return fmt.Errorf("[%s] comes after the [[products]] it belongs to", path)
					}
					if _, ok := p.Locales[keys[2]]; ok {
						return fmt.Errorf("[%s]: this product's %s text is set already", path, keys[2])
					}
					locale = keys[2]
					setLocale(p, locale, "", "")
					set = map[string]bool{}
				default:
					return fmt.Errorf("[%s]: a products file has [[products]] tables and [products.locales.LANG] under them", path)
				}
				return nil
			}
			keys, err := l.keys()
			if err != nil {
				return err
			}
			if !l.eat('=') {
				return errors.New("a line is key = value, a table header or a comment")
			}
			path := strings.Join(keys, ".")
			v, err := l.value()
			if err != nil && path == "price" {
				err = fmt.Errorf("%w (a price is a whole number of fen: 600 is \u00a56.00)", err)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if !l.end() {
				return fmt.Errorf("%s: something after the value", path)
			}
			if set[path] {
				return fmt.Errorf("%s is set twice", path)
			}
			set[path] = true
			switch {
			case p == nil:
				if path != "app" {
					return fmt.Errorf("%s: before the first [[products]], a products file has only app", path)
				}
				return str(path, v, &f.App)
			case locale != "":
				return setText(p, locale, path, v)
			case len(keys) == 3 && keys[0] == "locales":
				if _, ok := p.Locales[keys[1]]; !ok {
					setLocale(p, keys[1], "", "")
				}
				return setText(p, keys[1], keys[2], v)
			}
			return setField(p, path, v)
		}()
		if err != nil {
			return f, fmt.Errorf("line %d: %w", n+1, err)
		}
	}
	return f, nil
}

func setLocale(p *licence.Product, lang, title, description string) {
	if p.Locales == nil {
		p.Locales = map[string]licence.ProductText{}
	}
	p.Locales[lang] = licence.ProductText{Title: title, Description: description}
}

func setText(p *licence.Product, lang, key string, v any) error {
	t := p.Locales[lang]
	var err error
	switch key {
	case "title":
		err = str(key, v, &t.Title)
	case "description":
		err = str(key, v, &t.Description)
	default:
		return fmt.Errorf("%s: a product's text in a language is its title and description", key)
	}
	setLocale(p, lang, t.Title, t.Description)
	return err
}

func setField(p *licence.Product, key string, v any) error {
	switch key {
	case "app":
		return str(key, v, &p.App)
	case "id":
		return str(key, v, &p.ID)
	case "kind":
		return str(key, v, &p.Kind)
	case "title":
		return str(key, v, &p.Title)
	case "description":
		return str(key, v, &p.Description)
	case "price":
		n, ok := v.(int64)
		if !ok {
			return errors.New("price: a whole number of fen (600 is \u00a56.00)")
		}
		p.Price = n
		return nil
	case "period_days":
		n, ok := v.(int64)
		if !ok || n < 0 || n > 1<<20 {
			return errors.New("period_days: a whole number of days")
		}
		p.Period = int(n)
		return nil
	}
	return fmt.Errorf("%s: a product has id, kind, title, description, price, period_days and locales", key)
}

func str(key string, v any, to *string) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("%s: a string in quotes", key)
	}
	*to = s
	return nil
}

// tomlLine is a line of a TOML file being read, from s[i].
type tomlLine struct {
	s string
	i int
}

func (l *tomlLine) space() {
	for l.i < len(l.s) && (l.s[l.i] == ' ' || l.s[l.i] == '\t') {
		l.i++
	}
}

// end is whether only spaces and a comment are left.
func (l *tomlLine) end() bool {
	l.space()
	return l.i == len(l.s) || l.s[l.i] == '#'
}

func (l *tomlLine) eat(c byte) bool {
	l.space()
	if l.i < len(l.s) && l.s[l.i] == c {
		l.i++
		return true
	}
	return false
}

// keys is a dotted key: bare keys (letters, digits, _ and -) or quoted
// ones, between dots.
func (l *tomlLine) keys() ([]string, error) {
	var keys []string
	for {
		l.space()
		var k string
		switch {
		case l.i < len(l.s) && (l.s[l.i] == '"' || l.s[l.i] == '\''):
			var err error
			if k, err = l.str(); err != nil {
				return nil, err
			}
		default:
			start := l.i
			for l.i < len(l.s) && bareKey(l.s[l.i]) {
				l.i++
			}
			if l.i == start {
				return nil, errors.New("a key is letters, digits, _ and -, or quoted")
			}
			k = l.s[start:l.i]
		}
		keys = append(keys, k)
		if !l.eat('.') {
			return keys, nil
		}
	}
}

func bareKey(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// value is a string or an integer (int64).
func (l *tomlLine) value() (any, error) {
	l.space()
	if l.i < len(l.s) && (l.s[l.i] == '"' || l.s[l.i] == '\'') {
		return l.str()
	}
	start := l.i
	for l.i < len(l.s) && l.s[l.i] != ' ' && l.s[l.i] != '\t' && l.s[l.i] != '#' {
		l.i++
	}
	tok := l.s[start:l.i]
	digits := strings.TrimLeft(tok, "+-")
	switch {
	case tok == "":
		return nil, errors.New("no value")
	case len(tok)-len(digits) > 1 || digits == "" || strings.Trim(digits, "0123456789_") != "" ||
		strings.HasPrefix(digits, "_") || strings.HasSuffix(digits, "_") || strings.Contains(digits, "__"):
		if _, err := strconv.ParseFloat(strings.ReplaceAll(tok, "_", ""), 64); err == nil && strings.ContainsAny(tok, ".eE") {
			return nil, fmt.Errorf("%s is not a whole number", tok)
		}
		return nil, fmt.Errorf("%s: a value is a string in quotes or a whole number", tok)
	case len(digits) > 1 && digits[0] == '0':
		return nil, fmt.Errorf("%s: a number does not start with 0", tok)
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(tok, "_", ""), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s: too large", tok)
	}
	return n, nil
}

// str is a basic or literal string on the line.
func (l *tomlLine) str() (string, error) {
	q := l.s[l.i]
	if strings.HasPrefix(l.s[l.i:], strings.Repeat(string(q), 3)) {
		return "", errors.New("a text is one line: no multi-line strings")
	}
	l.i++
	var b strings.Builder
	for l.i < len(l.s) {
		c := l.s[l.i]
		switch {
		case c == q:
			l.i++
			return b.String(), nil
		case c < 0x20 && c != '\t' || c == 0x7f:
			return "", errors.New("a control character in a string")
		case c == '\\' && q == '"':
			r, err := l.escape()
			if err != nil {
				return "", err
			}
			b.WriteRune(r)
			continue
		}
		b.WriteByte(c)
		l.i++
	}
	return "", errors.New("a string not closed on its line")
}

// escape is the character the escape at s[i] stands for.
func (l *tomlLine) escape() (rune, error) {
	if l.i+1 >= len(l.s) {
		return 0, errors.New("a \\ at the end of the line")
	}
	c := l.s[l.i+1]
	l.i += 2
	switch c {
	case 'b':
		return '\b', nil
	case 't':
		return '\t', nil
	case 'n':
		return '\n', nil
	case 'f':
		return '\f', nil
	case 'r':
		return '\r', nil
	case 'e':
		return 0x1b, nil
	case '"', '\\':
		return rune(c), nil
	case 'u', 'U':
		n := 4
		if c == 'U' {
			n = 8
		}
		if l.i+n > len(l.s) {
			return 0, fmt.Errorf("\\%c takes %d hex digits", c, n)
		}
		v, err := strconv.ParseUint(l.s[l.i:l.i+n], 16, 32)
		if err != nil || !utf8.ValidRune(rune(v)) {
			return 0, fmt.Errorf("\\%c%s is not a character", c, l.s[l.i:l.i+n])
		}
		l.i += n
		return rune(v), nil
	}
	return 0, fmt.Errorf("\\%c is not an escape", c)
}
