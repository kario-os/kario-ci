package shell

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// mergePatch is framePatcher's patch on decoded frames, as the Shell made
// it before (it decoded every frame it sent): what framePatcher must
// still make.
func mergePatch(old, cur map[string]any) map[string]any {
	p := map[string]any{}
	for k := range old {
		if _, ok := cur[k]; !ok {
			p[k] = nil
		}
	}
	for k, v := range cur {
		o, had := old[k]
		if !had {
			p[k] = v
			continue
		}
		if d, changed := diffValue(o, v); changed {
			p[k] = d
		}
	}
	return p
}

func diffValue(o, v any) (any, bool) {
	switch vv := v.(type) {
	case map[string]any:
		if om, ok := o.(map[string]any); ok {
			sub := mergePatch(om, vv)
			return sub, len(sub) > 0
		}
	case []any:
		if oa, ok := o.([]any); ok && len(oa) == len(vv) && len(vv) > 0 {
			set := map[string]any{}
			for i := range vv {
				if d, changed := diffValue(oa[i], vv[i]); changed {
					set[strconv.Itoa(i)] = d
				}
			}
			if len(set) == 0 {
				return nil, false
			}
			if len(set) < len(vv) {
				return map[string]any{"$set": set}, true
			}
			return v, true
		}
	}
	return v, !reflect.DeepEqual(o, v)
}

// rawPatch is framePatcher's patch between two frames as JSON, decoded.
func rawPatch(t *testing.T, old, cur string) map[string]any {
	t.Helper()
	var p framePatcher
	msg, ok := p.message(nil, []byte(old), []byte(cur))
	if !ok {
		t.Fatalf("no patch from %s to %s", old, cur)
	}
	var m struct {
		T     string
		Patch map[string]any
	}
	if err := json.Unmarshal(msg, &m); err != nil || m.T != "patch" {
		t.Fatalf("patch message %s: %v", msg, err)
	}
	return m.Patch
}

// applyMerge is RFC 7386 as the renderer applies it (merge in
// paint/src/frame.rs).
func applyMerge(target map[string]any, patch map[string]any) map[string]any {
	out, _ := mergeValue(target, patch).(map[string]any)
	return out
}

func mergeValue(target, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	if set, ok := p["$set"].(map[string]any); ok {
		if arr, ok := target.([]any); ok {
			for i, v := range set {
				if n, err := strconv.Atoi(i); err == nil && n >= 0 && n < len(arr) {
					arr[n] = mergeValue(arr[n], v)
				}
			}
			return arr
		}
	}
	t, ok := target.(map[string]any)
	if !ok || t == nil {
		t = map[string]any{}
	}
	for k, v := range p {
		if v == nil {
			delete(t, k)
		} else {
			t[k] = mergeValue(t[k], v)
		}
	}
	return t
}

func TestMergePatchRoundTrip(t *testing.T) {
	decode := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	old := decode(`{"t":"frame","status":{"time":"10:00","bat":80},"body":[{"text":"a"}],"toast":"x","overlay":{"kind":"menu","items":[1,2]}}`)
	cur := decode(`{"t":"frame","status":{"time":"10:01","bat":80},"body":[{"text":"a"}],"overlay":{"kind":"menu","items":[1,2,3]},"idle":{"time":"10:01"}}`)
	p := mergePatch(old, cur)
	want := decode(`{"status":{"time":"10:01"},"toast":null,"overlay":{"items":[1,2,3]},"idle":{"time":"10:01"}}`)
	if !reflect.DeepEqual(p, want) {
		raw, _ := json.Marshal(p)
		t.Fatalf("patch %s", raw)
	}
	again := decode(`{"t":"frame","status":{"time":"10:00","bat":80},"body":[{"text":"a"}],"toast":"x","overlay":{"kind":"menu","items":[1,2]}}`)
	if got := applyMerge(again, p); !reflect.DeepEqual(got, cur) {
		t.Fatal("applying the patch does not give the new frame")
	}
	if len(mergePatch(cur, cur)) != 0 {
		t.Fatal("a patch between equal frames")
	}
}

func TestMergePatchArrays(t *testing.T) {
	decode := func(s string) map[string]any {
		var m map[string]any
		_ = json.Unmarshal([]byte(s), &m)
		return m
	}
	old := `{"body":[{"title":"a","pixels":"AAAA","focused":true},{"title":"b","pixels":"BBBB"},{"title":"c","pixels":"CCCC"}]}`
	cur := `{"body":[{"title":"a","pixels":"AAAA"},{"title":"b","pixels":"BBBB","focused":true},{"title":"c","pixels":"CCCC"}]}`
	p := mergePatch(decode(old), decode(cur))
	raw, _ := json.Marshal(p)
	if want := `{"body":{"$set":{"0":{"focused":null},"1":{"focused":true}}}}`; string(raw) != want {
		t.Fatalf("patch %s, want %s", raw, want)
	}
	if got := applyMerge(decode(old), p); !reflect.DeepEqual(got, decode(cur)) {
		t.Fatal("applying the array patch does not give the new frame")
	}
	longer := `{"body":[{"title":"a"},{"title":"b"},{"title":"c"},{"title":"d"}]}`
	if p := mergePatch(decode(old), decode(longer)); reflect.TypeOf(p["body"]).Kind() != reflect.Slice {
		t.Fatal("an array that changed length must be replaced whole")
	}
	for _, c := range [][2]string{{old, cur}, {old, longer}} {
		if p := rawPatch(t, c[0], c[1]); !reflect.DeepEqual(p, mergePatch(decode(c[0]), decode(c[1]))) {
			t.Errorf("from %s to %s: patch %v, want %v", c[0], c[1], p, mergePatch(decode(c[0]), decode(c[1])))
		}
	}
}

// The Shell makes patches from the frames as it encoded them, without
// decoding them (frames are sent up to 60 times a second; decoding each
// was a fifth of what making a frame allocated, 37-motion.md §7): the
// same patches as on the decoded frames, which give the new frame.
func TestFramePatchIsMergePatch(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 37))
	words := []string{"a", "Item 1", `qu"ote`, `back\slash`, "}],{[:", "<b>&amp;</b>", "\u2028", "\u4e2d\u6587", "", "null"}
	// nulls: values may be null; a patch cannot add one below the top
	// (RFC 7386 removes the members it sets to null), so the frames made
	// with them are not applied.
	nulls := false
	var value func(depth int) any
	value = func(depth int) any {
		switch k := rng.IntN(8); {
		case depth > 3 || k < 2:
			return words[rng.IntN(len(words))]
		case k == 2:
			return float64(rng.IntN(2000)-1000) / float64(1+rng.IntN(8))
		case k == 3 || k == 4 && !nulls:
			return rng.IntN(2) == 0
		case k == 4:
			return nil
		case k == 5:
			a := make([]any, rng.IntN(5))
			for i := range a {
				a[i] = value(depth + 1)
			}
			return a
		}
		m := map[string]any{}
		for range rng.IntN(6) {
			m[words[rng.IntN(len(words))]+strconv.Itoa(rng.IntN(3))] = value(depth + 1)
		}
		return m
	}
	// mutate changes some of x, as the next frame does.
	var mutate func(x any) any
	mutate = func(x any) any {
		switch v := x.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, e := range v {
				switch rng.IntN(10) {
				case 0: // removed
				case 1, 2:
					out[k] = mutate(e)
				default:
					out[k] = e
				}
			}
			if rng.IntN(4) == 0 {
				out["new"+strconv.Itoa(rng.IntN(3))] = value(2)
			}
			return out
		case []any:
			if rng.IntN(5) == 0 {
				return append(slices.Clone(v), value(2))
			}
			out := slices.Clone(v)
			for i := range out {
				if rng.IntN(3) == 0 {
					out[i] = mutate(out[i])
				}
			}
			return out
		}
		if rng.IntN(2) == 0 {
			return value(3)
		}
		return x
	}
	decode := func(b []byte) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	var p framePatcher
	var msg []byte
	patched, applied := 0, 0
	for i := range 4000 {
		nulls = i%2 == 0
		old := map[string]any{"t": "frame", "body": []any{value(1), value(1), value(1)}, "status": value(1)}
		cur, ok := mutate(old).(map[string]any)
		if !ok {
			continue
		}
		ob, _ := json.Marshal(old)
		cb, _ := json.Marshal(cur)
		if string(ob) == string(cb) {
			continue
		}
		var ok2 bool
		if msg, ok2 = p.message(msg[:0], ob, cb); !ok2 {
			t.Fatalf("no patch from %s to %s", ob, cb)
		}
		var got struct {
			T     string
			Patch map[string]any
		}
		if err := json.Unmarshal(msg, &got); err != nil || got.T != "patch" {
			t.Fatalf("patch message %s: %v", msg, err)
		}
		if want := mergePatch(decode(ob), decode(cb)); !reflect.DeepEqual(got.Patch, want) {
			wb, _ := json.Marshal(want)
			t.Fatalf("from %s\nto   %s\npatch %s\nwant  %s", ob, cb, msg, wb)
		}
		patched++
		if nulls {
			continue
		}
		if !reflect.DeepEqual(applyMerge(decode(ob), got.Patch), decode(cb)) {
			t.Fatalf("from %s to %s: patch %s does not give it", ob, cb, msg)
		}
		applied++
	}
	if patched < 2000 || applied < 1000 {
		t.Fatalf("only %d pairs of frames differed, %d applied", patched, applied)
	}
}

// A patch allocates nothing once the patcher has made one as deep.
func TestFramePatchAllocatesNothing(t *testing.T) {
	old := []byte(`{"t":"frame","status":{"time":"10:00","bat":80},"body":[{"title":"a","focused":true},{"title":"b"},{"title":"c"}],"toast":"x"}`)
	cur := []byte(`{"t":"frame","status":{"time":"10:01","bat":80},"body":[{"title":"a"},{"title":"b","focused":true},{"title":"c"}],"idle":{"time":"10:01"}}`)
	var p framePatcher
	msg, _ := p.message(nil, old, cur)
	if n := testing.AllocsPerRun(100, func() { msg, _ = p.message(msg[:0], old, cur) }); n != 0 {
		t.Errorf("%v allocations a patch", n)
	}
}
