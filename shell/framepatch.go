package shell

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// frameBufs are where Push encodes frames: two, so that the last frame
// sent (GUI.last) stays where it was encoded while the next one is.
type frameBufs struct {
	buf [2]bytes.Buffer
	enc [2]*json.Encoder
	n   int
}

// encode is f as json.Marshal writes it, valid until the encode after the
// next sent.
func (b *frameBufs) encode(f *Frame) ([]byte, error) {
	i := b.n
	if b.enc[i] == nil {
		b.enc[i] = json.NewEncoder(&b.buf[i])
	}
	b.buf[i].Reset()
	if err := b.enc[i].Encode(f); err != nil {
		return nil, err
	}
	out := b.buf[i].Bytes()
	return out[:len(out)-1], nil
}

// sent: the frame encode returned last went to the renderer.
func (b *frameBufs) sent() { b.n ^= 1 }

// framePatcher makes patch messages from two frames as encoding/json
// writes them, without decoding them: no spaces, and equal values written
// alike, so equal bytes are equal values.
type framePatcher struct {
	m   []span // the members or elements of the objects and arrays being compared
	bad bool
}

// span is an object's member (key quoted, as written) or an array's
// element (no key).
type span struct{ key, val []byte }

// message appends to dst {"patch": P, "t": "patch"}, P being the JSON
// merge patch (RFC 7386) turning the frame old into cur: changed members,
// null for removed ones, objects patched member by member, other values
// replaced whole. One extension: an array that keeps its length is patched
// element by element as {"$set": {"<index>": patch}}, so moving the focus
// in a grid of photo thumbnails does not resend them all (frames never
// contain a "$set" member). false when either is not an object as
// encoding/json writes one.
func (p *framePatcher) message(dst, old, cur []byte) ([]byte, bool) {
	p.m, p.bad = p.m[:0], false
	if len(old) < 2 || len(cur) < 2 || old[0] != '{' || cur[0] != '{' {
		return dst, false
	}
	dst = append(dst, `{"patch":`...)
	var changed bool
	if dst, changed = p.object(dst, old, cur); !changed {
		dst = append(dst, "{}"...)
	}
	return append(dst, `,"t":"patch"}`...), !p.bad
}

// value appends the patch turning o into v; false, dst as it was, when
// they are equal.
func (p *framePatcher) value(dst, o, v []byte) ([]byte, bool) {
	if bytes.Equal(o, v) {
		return dst, false
	}
	if len(o) > 0 && len(v) > 0 {
		switch {
		case o[0] == '{' && v[0] == '{':
			return p.object(dst, o, v)
		case o[0] == '[' && v[0] == '[':
			return p.array(dst, o, v)
		}
	}
	return append(dst, v...), true
}

func (p *framePatcher) object(dst, o, v []byte) ([]byte, bool) {
	base := len(p.m)
	p.members(o)
	mid := len(p.m)
	p.members(v)
	end := len(p.m)
	start, n := len(dst), 0
	dst = append(dst, '{')
	key := func(k []byte) {
		if n > 0 {
			dst = append(dst, ',')
		}
		dst = append(append(dst, k...), ':')
		n++
	}
	hint := base
	for i := mid; i < end; i++ {
		k, val := p.m[i].key, p.m[i].val
		j := p.find(base, mid, hint, k)
		if j < 0 {
			key(k)
			dst = append(dst, val...)
			continue
		}
		hint = j + 1
		mark, was := len(dst), n
		key(k)
		var changed bool
		if dst, changed = p.value(dst, p.m[j].val, val); !changed {
			dst, n = dst[:mark], was
		}
	}
	hint = mid
	for j := base; j < mid; j++ {
		if i := p.find(mid, end, hint, p.m[j].key); i >= 0 {
			hint = i + 1
			continue
		}
		key(p.m[j].key)
		dst = append(dst, "null"...)
	}
	p.m = p.m[:base]
	if n == 0 {
		return dst[:start], false
	}
	return append(dst, '}'), true
}

func (p *framePatcher) array(dst, o, v []byte) ([]byte, bool) {
	base := len(p.m)
	p.elements(o)
	mid := len(p.m)
	p.elements(v)
	n := mid - base
	if n == 0 || len(p.m)-mid != n {
		p.m = p.m[:base]
		return append(dst, v...), true
	}
	start, changed := len(dst), 0
	dst = append(dst, `{"$set":{`...)
	for i := 0; i < n; i++ {
		mark := len(dst)
		if changed > 0 {
			dst = append(dst, ',')
		}
		dst = append(strconv.AppendInt(append(dst, '"'), int64(i), 10), '"', ':')
		var ch bool
		if dst, ch = p.value(dst, p.m[base+i].val, p.m[mid+i].val); !ch {
			dst = dst[:mark]
		} else {
			changed++
		}
	}
	p.m = p.m[:base]
	switch changed {
	case 0:
		return dst[:start], false
	case n:
		return append(dst[:start], v...), true
	}
	return append(dst, '}', '}'), true
}

// find is the index of the member named k among p.m[from:to], looked for
// from hint on (members come in the same order in both frames), -1 if
// there is none.
func (p *framePatcher) find(from, to, hint int, k []byte) int {
	for i := range to - from {
		j := hint + i
		if j >= to {
			j -= to - from
		}
		if bytes.Equal(p.m[j].key, k) {
			return j
		}
	}
	return -1
}

// members appends the members of the object b to p.m.
func (p *framePatcher) members(b []byte) {
	for i := 1; i < len(b)-1; {
		if b[i] == ',' {
			i++
		}
		ke := jsonString(b, i)
		if ke < 0 || ke >= len(b) || b[ke] != ':' {
			p.bad = true
			return
		}
		ve := jsonValue(b, ke+1)
		if ve < 0 {
			p.bad = true
			return
		}
		p.m = append(p.m, span{b[i:ke], b[ke+1 : ve]})
		i = ve
	}
}

// elements appends the elements of the array b to p.m.
func (p *framePatcher) elements(b []byte) {
	for i := 1; i < len(b)-1; {
		if b[i] == ',' {
			i++
		}
		e := jsonValue(b, i)
		if e < 0 {
			p.bad = true
			return
		}
		p.m = append(p.m, span{val: b[i:e]})
		i = e
	}
}

// jsonValue is the end of the value starting at b[i], -1 if it has none.
func jsonValue(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		return jsonString(b, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(b); j++ {
			switch b[j] {
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return j + 1
				}
			case '"':
				e := jsonString(b, j)
				if e < 0 {
					return -1
				}
				j = e - 1
			}
		}
		return -1
	}
	j := i
	for j < len(b) && b[j] != ',' && b[j] != '}' && b[j] != ']' {
		j++
	}
	return j
}

// jsonString is the end of the string starting at b[i], -1 if it has none.
func jsonString(b []byte, i int) int {
	if i >= len(b) || b[i] != '"' {
		return -1
	}
	for j := i + 1; j < len(b); j++ {
		switch b[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return -1
}
