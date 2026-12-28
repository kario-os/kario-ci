package appreview

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The malware check: rules in YARA's language, run by an engine of this
// package that reads its common part (text, hex and regular expression
// strings with nocase, wide, ascii and fullword; conditions of and, or,
// not, parentheses, string references, "any/all/N of them" or of a set,
// filesize and uintN(offset) comparisons). Modules (pe, elf, math),
// counts, offsets and loops are not read: a rule using them is skipped,
// and said so. The rules shipped are Kario's own (rules/kario.yar);
// an operator adds others, read by this engine or by the yara program.
//
// rules/kario.yar is in the programs XORed with a key (rules_gen.go,
// written by go generate), never as text: its pool URLs, miner names and
// reverse shells' command lines are what a host's anti-virus looks for in
// a miner or a backdoor, and it removes or kills the program holding them.

//go:generate go run rulegen.go

func builtinRules() string {
	b := []byte(builtinRulesXOR)
	for i := range b {
		b[i] ^= rulesKey[i%len(rulesKey)]
	}
	return string(b)
}

// Match is a rule that matched a file.
type Match struct {
	Rule string `json:"rule"`
	File string `json:"file"`
	// Strings are the rule's strings found in the file.
	Strings     []string `json:"strings,omitempty"`
	Description string   `json:"description,omitempty"`
	// Engine: "kario" (this package's) or "yara".
	Engine string `json:"engine"`
}

// Rule is one rule as this engine reads it.
type Rule struct {
	Name, Description string
	strs              []yaraString
	cond              yaraExpr
}

type yaraString struct {
	id       string
	pats     [][]byte
	re       *regexp.Regexp
	hex      []hexByte
	nocase   bool
	fullword bool
}

type hexByte struct {
	b, mask byte
	// jump: any 0 to n bytes (n -1: any number) in place of a byte.
	jump int
	gap  bool
}

// ParseRules reads rules; skipped are those it cannot run, with why.
func ParseRules(src string) (rules []Rule, skipped []string, err error) {
	p := &yaraParser{toks: yaraTokens(src)}
	for !p.done() {
		switch t := p.next(); t {
		case "import", "include":
			p.next()
		case "private", "global":
		case "rule":
			r, perr := p.rule()
			if perr != nil {
				var unsup unsupported
				if !errors.As(perr, &unsup) {
					return nil, nil, perr
				}
				skipped = append(skipped, fmt.Sprintf("%s: %v", r.Name, perr))
				p.skipRule()
				continue
			}
			rules = append(rules, r)
		default:
			return nil, nil, fmt.Errorf("yara: %q where a rule begins", t)
		}
	}
	return rules, skipped, nil
}

type unsupported string

func (u unsupported) Error() string { return "not read by this engine: " + string(u) }

// Scan runs the rules over a package's files.
func Scan(rules []Rule, files map[string][]byte) []Match {
	var out []Match
	for _, name := range slices.Sorted(maps.Keys(files)) {
		raw := files[name]
		var low []byte
		for i := range rules {
			r := &rules[i]
			found := map[string]bool{}
			for _, s := range r.strs {
				if s.nocase && low == nil {
					low = bytes.ToLower(raw)
				}
				found[s.id] = s.in(raw, low)
			}
			if r.cond.eval(found, raw) {
				m := Match{Rule: r.Name, File: name, Description: r.Description, Engine: "kario"}
				for _, s := range r.strs {
					if found[s.id] {
						m.Strings = append(m.Strings, s.id)
					}
				}
				out = append(out, m)
			}
		}
	}
	return out
}

func (s *yaraString) in(raw, low []byte) bool {
	switch {
	case s.re != nil:
		return s.re.Match(raw)
	case s.hex != nil:
		return hexAt(raw, s.hex)
	}
	hay := raw
	if s.nocase {
		hay = low
	}
	for _, p := range s.pats {
		for off := 0; ; {
			i := bytes.Index(hay[off:], p)
			if i < 0 {
				break
			}
			i += off
			if !s.fullword || wordEdge(hay, i-1) && wordEdge(hay, i+len(p)) {
				return true
			}
			off = i + 1
		}
	}
	return false
}

func wordEdge(b []byte, i int) bool {
	if i < 0 || i >= len(b) {
		return true
	}
	c := rune(b[i])
	return !unicode.IsLetter(c) && !unicode.IsDigit(c) && c != '_'
}

func hexAt(raw []byte, pat []hexByte) bool {
	for i := range raw {
		if hexMatch(raw[i:], pat) {
			return true
		}
	}
	return false
}

func hexMatch(raw []byte, pat []hexByte) bool {
	for j, h := range pat {
		if h.gap {
			for n := 0; h.jump < 0 || n <= h.jump; n++ {
				if n > len(raw) {
					return false
				}
				if hexMatch(raw[n:], pat[j+1:]) {
					return true
				}
			}
			return false
		}
		if len(raw) == 0 || raw[0]&h.mask != h.b {
			return false
		}
		raw = raw[1:]
	}
	return true
}

// yaraExpr is a condition.
type yaraExpr interface {
	eval(found map[string]bool, raw []byte) bool
}

type (
	yaraAnd   [2]yaraExpr
	yaraOr    [2]yaraExpr
	yaraNot   struct{ e yaraExpr }
	yaraRef   string
	yaraTrue  bool
	yaraCount struct {
		n   int // -1: all
		ids []string
	}
	yaraCmp struct {
		left  func(raw []byte) (int64, bool)
		op    string
		right int64
	}
)

func (e yaraAnd) eval(f map[string]bool, raw []byte) bool {
	return e[0].eval(f, raw) && e[1].eval(f, raw)
}
func (e yaraOr) eval(f map[string]bool, raw []byte) bool {
	return e[0].eval(f, raw) || e[1].eval(f, raw)
}
func (e yaraNot) eval(f map[string]bool, raw []byte) bool { return !e.e.eval(f, raw) }
func (e yaraRef) eval(f map[string]bool, _ []byte) bool   { return f[string(e)] }
func (e yaraTrue) eval(map[string]bool, []byte) bool      { return bool(e) }

func (e yaraCount) eval(f map[string]bool, _ []byte) bool {
	n := 0
	for _, id := range e.ids {
		if f[id] {
			n++
		}
	}
	if e.n < 0 {
		return n == len(e.ids) && n > 0
	}
	return n >= e.n
}

func (e yaraCmp) eval(_ map[string]bool, raw []byte) bool {
	v, ok := e.left(raw)
	if !ok {
		return false
	}
	switch e.op {
	case "==":
		return v == e.right
	case "!=":
		return v != e.right
	case "<":
		return v < e.right
	case "<=":
		return v <= e.right
	case ">":
		return v > e.right
	case ">=":
		return v >= e.right
	}
	return false
}

// yaraTokens splits rules into words, strings ("..."), regular
// expressions (/.../ after =), hex strings ({ ... } after =) and
// punctuation, comments left out.
func yaraTokens(src string) []string {
	var toks []string
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return append(toks, "/*")
			}
			i += end + 4
		case c == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			toks = append(toks, src[i:min(j+1, len(src))])
			i = j + 1
		case c == '/' && len(toks) > 0 && toks[len(toks)-1] == "=":
			j := i + 1
			for j < len(src) && src[j] != '/' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			j++
			for j < len(src) && (src[j] == 'i' || src[j] == 's') {
				j++
			}
			toks = append(toks, src[i:min(j, len(src))])
			i = j
		case c == '{' && len(toks) > 0 && toks[len(toks)-1] == "=":
			j := strings.IndexByte(src[i:], '}')
			if j < 0 {
				return append(toks, src[i:])
			}
			toks = append(toks, src[i:i+j+1])
			i += j + 1
		case strings.ContainsRune("<>=!", rune(c)) && i+1 < len(src) && src[i+1] == '=':
			toks = append(toks, src[i:i+2])
			i += 2
		case strings.ContainsRune("{}():,=<>*", rune(c)):
			toks = append(toks, string(c))
			i++
		default:
			j := i
			for j < len(src) && !strings.ContainsRune(" \t\r\n{}():,=<>!\"", rune(src[j])) {
				j++
			}
			if j == i {
				j++
			}
			toks = append(toks, src[i:j])
			i = j
		}
	}
	return toks
}

type yaraParser struct {
	toks []string
	i    int
	strs []yaraString
}

func (p *yaraParser) done() bool { return p.i >= len(p.toks) }

func (p *yaraParser) peek() string {
	if p.done() {
		return ""
	}
	return p.toks[p.i]
}

func (p *yaraParser) next() string {
	t := p.peek()
	p.i++
	return t
}

func (p *yaraParser) want(t string) error {
	if got := p.next(); got != t {
		return fmt.Errorf("yara: %q where %q goes", got, t)
	}
	return nil
}

func (p *yaraParser) skipRule() {
	depth := 0
	for !p.done() {
		switch p.next() {
		case "{":
			depth++
		case "}":
			if depth--; depth <= 0 {
				return
			}
		}
	}
}

func (p *yaraParser) rule() (Rule, error) {
	start := p.i
	r := Rule{Name: p.next()}
	if p.peek() == ":" {
		p.next()
		for p.peek() != "{" && !p.done() {
			p.next()
		}
	}
	if err := p.want("{"); err != nil {
		return r, err
	}
	p.strs = nil
	for {
		switch sec := p.next(); sec {
		case "meta":
			if err := p.want(":"); err != nil {
				return r, err
			}
			for p.i+1 < len(p.toks) && p.toks[p.i+1] == "=" {
				key := p.next()
				p.next()
				val := p.next()
				if key == "description" {
					r.Description, _ = strconv.Unquote(val)
				}
			}
		case "strings":
			if err := p.want(":"); err != nil {
				return r, err
			}
			for strings.HasPrefix(p.peek(), "$") {
				s, err := p.str()
				if err != nil {
					return r, err
				}
				p.strs = append(p.strs, s)
			}
		case "condition":
			if err := p.want(":"); err != nil {
				return r, err
			}
			e, err := p.or()
			if err != nil {
				p.i = start
				return r, err
			}
			if err := p.want("}"); err != nil {
				return r, err
			}
			r.strs, r.cond = p.strs, e
			return r, nil
		default:
			return r, fmt.Errorf("yara: rule %s: %q where a section goes", r.Name, sec)
		}
	}
}

func (p *yaraParser) str() (yaraString, error) {
	s := yaraString{id: p.next()}
	if err := p.want("="); err != nil {
		return s, err
	}
	val := p.next()
	var wide, ascii bool
mods:
	for {
		switch p.peek() {
		case "nocase":
			s.nocase = true
		case "wide":
			wide = true
		case "ascii":
			ascii = true
		case "fullword":
			s.fullword = true
		case "private":
		case "xor", "base64", "base64wide":
			return s, unsupported("the modifier " + p.peek())
		default:
			break mods
		}
		p.next()
	}
	switch {
	case strings.HasPrefix(val, `"`):
		text, err := strconv.Unquote(val)
		if err != nil {
			return s, fmt.Errorf("yara: %s: %v", s.id, err)
		}
		if s.nocase {
			text = strings.ToLower(text)
		}
		if ascii || !wide {
			s.pats = append(s.pats, []byte(text))
		}
		if wide {
			var w []byte
			for _, b := range []byte(text) {
				w = append(w, b, 0)
			}
			s.pats = append(s.pats, w)
		}
	case strings.HasPrefix(val, "/"):
		end := strings.LastIndexByte(val, '/')
		expr := val[1:end]
		if flags := val[end+1:]; flags != "" {
			expr = "(?" + flags + ")" + expr
		}
		if s.nocase {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return s, unsupported("the regular expression " + val)
		}
		s.re = re
	case strings.HasPrefix(val, "{"):
		h, err := parseHex(strings.Trim(val, "{}"))
		if err != nil {
			return s, err
		}
		s.hex = h
	default:
		return s, fmt.Errorf("yara: %s: %q is not a string", s.id, val)
	}
	return s, nil
}

func parseHex(src string) ([]hexByte, error) {
	var out []hexByte
	f := strings.Fields(strings.NewReplacer("[", " [", "]", "] ", "(", " ( ", ")", " ) ", "|", " | ").Replace(src))
	var toks []string
	for _, w := range f {
		if strings.HasPrefix(w, "[") {
			toks = append(toks, w)
			continue
		}
		for len(w) >= 2 {
			toks = append(toks, w[:2])
			w = w[2:]
		}
		if w != "" {
			toks = append(toks, w)
		}
	}
	for _, t := range toks {
		switch {
		case t == "(" || t == ")" || t == "|":
			return nil, unsupported("alternatives in a hex string")
		case strings.HasPrefix(t, "["):
			body := strings.Trim(t, "[]")
			lo, hi, ranged := strings.Cut(body, "-")
			n := -1
			if !ranged {
				hi = lo
			}
			if hi != "" {
				v, err := strconv.Atoi(hi)
				if err != nil {
					return nil, fmt.Errorf("yara: jump %s", t)
				}
				n = v
			}
			l := 0
			if lo != "" {
				l, _ = strconv.Atoi(lo)
			}
			for range l {
				out = append(out, hexByte{})
			}
			if n < 0 {
				out = append(out, hexByte{gap: true, jump: -1})
			} else if n > l {
				out = append(out, hexByte{gap: true, jump: n - l})
			}
		case len(t) == 2:
			var h hexByte
			for k, c := range []byte(t) {
				shift := uint(4 * (1 - k))
				if c == '?' {
					continue
				}
				v, err := hex.DecodeString("0" + string(c))
				if err != nil {
					return nil, fmt.Errorf("yara: hex %q", t)
				}
				h.b |= v[0] << shift
				h.mask |= 0xf << shift
			}
			out = append(out, h)
		default:
			return nil, fmt.Errorf("yara: hex %q", t)
		}
	}
	return out, nil
}

func (p *yaraParser) or() (yaraExpr, error) {
	l, err := p.and()
	for err == nil && p.peek() == "or" {
		p.next()
		var r yaraExpr
		if r, err = p.and(); err == nil {
			l = yaraOr{l, r}
		}
	}
	return l, err
}

func (p *yaraParser) and() (yaraExpr, error) {
	l, err := p.unary()
	for err == nil && p.peek() == "and" {
		p.next()
		var r yaraExpr
		if r, err = p.unary(); err == nil {
			l = yaraAnd{l, r}
		}
	}
	return l, err
}

func (p *yaraParser) unary() (yaraExpr, error) {
	t := p.next()
	switch {
	case t == "not":
		e, err := p.unary()
		return yaraNot{e}, err
	case t == "(":
		e, err := p.or()
		if err == nil {
			err = p.want(")")
		}
		return e, err
	case t == "true" || t == "false":
		return yaraTrue(t == "true"), nil
	case t == "any" || t == "all" || isNumber(t) && p.peek() == "of":
		n := -1
		if t == "any" {
			n = 1
		} else if t != "all" {
			n, _ = strconv.Atoi(t)
		}
		if err := p.want("of"); err != nil {
			return nil, err
		}
		ids, err := p.set()
		return yaraCount{n: n, ids: ids}, err
	case strings.HasPrefix(t, "$"):
		if p.peek() == "at" || p.peek() == "in" {
			return nil, unsupported("string offsets")
		}
		if !p.has(t) {
			return nil, fmt.Errorf("yara: %s is not one of the rule's strings", t)
		}
		return yaraRef(t), nil
	case t == "filesize":
		return p.cmp(func(raw []byte) (int64, bool) { return int64(len(raw)), true })
	case strings.HasPrefix(t, "uint8") || strings.HasPrefix(t, "uint16") || strings.HasPrefix(t, "uint32"):
		return p.uint(t)
	case strings.HasPrefix(t, "#") || strings.HasPrefix(t, "@") || strings.HasPrefix(t, "!"):
		return nil, unsupported("string counts and offsets")
	case strings.Contains(t, "."):
		return nil, unsupported("the module " + strings.SplitN(t, ".", 2)[0])
	case t == "for":
		return nil, unsupported("loops")
	case t == "" || strings.ContainsAny(t[:1], "{}()\":,=<>"):
		return nil, fmt.Errorf("yara: %q where a condition goes", t)
	}
	return nil, unsupported(fmt.Sprintf("%q in a condition", t))
}

func (p *yaraParser) has(id string) bool {
	return slices.ContainsFunc(p.strs, func(s yaraString) bool { return s.id == id })
}

func (p *yaraParser) set() ([]string, error) {
	var pats []string
	if t := p.next(); t == "them" {
		pats = []string{"$*"}
	} else if t == "(" {
		for {
			id := p.next()
			if p.peek() == "*" {
				id += p.next()
			}
			pats = append(pats, id)
			if t := p.next(); t == ")" {
				break
			} else if t != "," {
				return nil, fmt.Errorf("yara: %q in a set of strings", t)
			}
		}
	} else {
		return nil, fmt.Errorf("yara: %q where a set of strings goes", t)
	}
	var ids []string
	for _, s := range p.strs {
		for _, pat := range pats {
			if pat == s.id || strings.HasSuffix(pat, "*") && strings.HasPrefix(s.id, strings.TrimSuffix(pat, "*")) {
				ids = append(ids, s.id)
				break
			}
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("yara: a set of no strings")
	}
	return ids, nil
}

func (p *yaraParser) uint(t string) (yaraExpr, error) {
	size := map[string]int{"uint8": 1, "uint16": 2, "uint32": 4, "uint16be": 2, "uint32be": 4}[t]
	if size == 0 {
		return nil, unsupported(t)
	}
	if err := p.want("("); err != nil {
		return nil, err
	}
	off, err := yaraNumber(p.next())
	if err != nil {
		return nil, err
	}
	if err := p.want(")"); err != nil {
		return nil, err
	}
	be := strings.HasSuffix(t, "be")
	return p.cmp(func(raw []byte) (int64, bool) {
		if off < 0 || int(off)+size > len(raw) {
			return 0, false
		}
		b := raw[off : int(off)+size]
		switch {
		case size == 1:
			return int64(b[0]), true
		case size == 2 && be:
			return int64(binary.BigEndian.Uint16(b)), true
		case size == 2:
			return int64(binary.LittleEndian.Uint16(b)), true
		case be:
			return int64(binary.BigEndian.Uint32(b)), true
		}
		return int64(binary.LittleEndian.Uint32(b)), true
	})
}

func (p *yaraParser) cmp(left func([]byte) (int64, bool)) (yaraExpr, error) {
	op := p.next()
	switch op {
	case "==", "!=", "<=", ">=":
	case "<", ">":
		if p.peek() == "=" {
			op += p.next()
		}
	case "=":
		if p.peek() == "=" {
			p.next()
			op = "=="
		}
	default:
		return nil, fmt.Errorf("yara: %q where a comparison goes", op)
	}
	n, err := yaraNumber(p.next())
	return yaraCmp{left: left, op: op, right: n}, err
}

func isNumber(t string) bool {
	_, err := strconv.Atoi(t)
	return err == nil
}

func yaraNumber(t string) (int64, error) {
	mul := int64(1)
	switch {
	case strings.HasSuffix(t, "KB"):
		mul, t = 1024, strings.TrimSuffix(t, "KB")
	case strings.HasSuffix(t, "MB"):
		mul, t = 1024*1024, strings.TrimSuffix(t, "MB")
	}
	n, err := strconv.ParseInt(t, 0, 64)
	if err != nil {
		return 0, fmt.Errorf("yara: %q is not a number", t)
	}
	return n * mul, nil
}

// Rules are the rules shipped and the operator's in dir (*.yar, *.yara;
// "" none), with the rules of dir this engine skips.
func Rules(dir string) ([]Rule, []string, error) {
	rules, skipped, err := ParseRules(builtinRules())
	if err != nil {
		return nil, nil, fmt.Errorf("the rules shipped: %w", err)
	}
	for _, f := range ruleFiles(dir) {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, err
		}
		more, skip, err := ParseRules(string(raw))
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: %v", filepath.Base(f), err))
			continue
		}
		rules = append(rules, more...)
		for _, s := range skip {
			skipped = append(skipped, filepath.Base(f)+": "+s)
		}
	}
	return rules, skipped, nil
}

func ruleFiles(dir string) []string {
	if dir == "" {
		return nil
	}
	a, _ := filepath.Glob(filepath.Join(dir, "*.yar"))
	b, _ := filepath.Glob(filepath.Join(dir, "*.yara"))
	return append(a, b...)
}

// yaraProgram runs the yara program with the operator's rules over the
// unpacked package: what it finds, or why it could not run.
func yaraProgram(bin, dir, unpacked string, timeout time.Duration) ([]Match, error) {
	files := ruleFiles(dir)
	if len(files) == 0 {
		return nil, nil
	}
	cmd := exec.Command(bin, append(append([]string{"-r", "-w"}, files...), unpacked)...)
	cmd.WaitDelay = time.Second
	done := time.AfterFunc(timeout, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	out, err := cmd.Output()
	done.Stop()
	if err != nil {
		return nil, fmt.Errorf("%s: %v", bin, err)
	}
	var found []Match
	for _, line := range strings.Split(string(out), "\n") {
		rule, path, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		rel, err := filepath.Rel(unpacked, path)
		if err != nil {
			rel = path
		}
		found = append(found, Match{Rule: rule, File: filepath.ToSlash(rel), Engine: "yara"})
	}
	return found, nil
}
