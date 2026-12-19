package shell

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	cv "github.com/kario-os/kario/canvas"
)

// Mermaid fences in doc nodes are drawn as Unicode box art by lovely-mermaid
// (Apache-2.0, the library dsh-TUI uses), bundled into one script and run in
// goja: no browser and no DOM. The kinds it draws are those its registry
// names (docs/22 §3.2); the others show their source, and we draw none
// ourselves. Regenerate with `make mermaid-bundle`; `make mermaid-check`
// says when npm has a newer release.
//
//go:embed mermaid/lovely-mermaid.iife.js
var mermaidJS string

var mermaidRT struct {
	sync.Mutex
	rt           *goja.Runtime
	render, kind goja.Callable
	err          error
}

type mermaidArt struct {
	lines [][]srune
	width int
}

// goja has no Intl; lovely-mermaid only needs grapheme segmentation. Code
// points with combining marks, ZWJ sequences and variation selectors folded
// in are enough for CJK and common symbols.
const intlSegmenterShim = `
var Intl = globalThis.Intl || {};
if (!Intl.Segmenter) {
  Intl.Segmenter = function () {
    this.segment = function (s) {
      var cps = Array.from(String(s)), out = [], index = 0;
      for (var k = 0; k < cps.length; k++) {
        var g = cps[k];
        while (k + 1 < cps.length && /[\u0300-\u036f\u200d\ufe0e\ufe0f\u20e3]/.test(cps[k + 1])) {
          g += cps[++k];
          if (cps[k] === "\u200d" && k + 1 < cps.length) g += cps[++k];
        }
        out.push({ segment: g, index: index, input: s });
        index += g.length;
      }
      return out;
    };
  };
}
globalThis.Intl = Intl;
`

func loadMermaid() error {
	if mermaidRT.rt != nil || mermaidRT.err != nil {
		return mermaidRT.err
	}
	rt := goja.New()
	if _, err := rt.RunString(intlSegmenterShim); err != nil {
		mermaidRT.err = err
		return err
	}
	if _, err := rt.RunString(mermaidJS); err != nil {
		mermaidRT.err = err
		return err
	}
	lib := rt.Get("LovelyMermaid").ToObject(rt)
	fn, ok := goja.AssertFunction(lib.Get("render"))
	kind, ok2 := goja.AssertFunction(lib.Get("diagramKind"))
	if !ok || !ok2 {
		mermaidRT.err = fmt.Errorf("lovely-mermaid: render or diagramKind not found")
		return mermaidRT.err
	}
	mermaidRT.rt, mermaidRT.render, mermaidRT.kind = rt, fn, kind
	return nil
}

var mermaidStyles = map[string]cv.Style{
	"border": st(colAccent, colBG),
	"edge":   st(colDim, colBG),
	"text":   stBase,
}

// renderMermaidOnce is the library's drawing of src, nil when it draws
// none, and the kind its header names ("" for one it does not draw).
func renderMermaidOnce(src string) (*mermaidArt, string, error) {
	mermaidRT.Lock()
	defer mermaidRT.Unlock()
	if err := loadMermaid(); err != nil {
		return nil, "", err
	}
	rt := mermaidRT.rt
	t := time.AfterFunc(800*time.Millisecond, func() { rt.Interrupt("mermaid render timeout") })
	defer func() {
		t.Stop()
		rt.ClearInterrupt()
	}()
	k, err := mermaidRT.kind(goja.Undefined(), rt.ToValue(src))
	if err != nil {
		return nil, "", err
	}
	kind := ""
	if k != nil && !goja.IsNull(k) && !goja.IsUndefined(k) {
		kind = k.String()
	}
	v, err := mermaidRT.render(goja.Undefined(), rt.ToValue(src))
	if err != nil {
		return nil, kind, err
	}
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return nil, kind, nil
	}
	obj := v.ToObject(rt)
	art := &mermaidArt{width: int(obj.Get("width").ToInteger())}
	var styled []any
	if err := rt.ExportTo(obj.Get("styled"), &styled); err != nil {
		return nil, kind, err
	}
	for _, rowAny := range styled {
		row, _ := rowAny.([]any)
		var line []srune
		for _, segAny := range row {
			seg, _ := segAny.(map[string]any)
			text, _ := seg["text"].(string)
			role, _ := seg["role"].(string)
			s, ok := mermaidStyles[role]
			if !ok {
				s = stBase
			}
			line = append(line, runesOf(text, s)...)
		}
		art.lines = append(art.lines, line)
	}
	return art, kind, nil
}

var (
	flowHeader  = regexp.MustCompile(`(?m)^([ \t]*(?:flowchart|graph))(?:[ \t]+(TB|TD|BT|LR|RL))?([ \t\r]*(?:;|$))`)
	graphHeader = regexp.MustCompile(`(?m)^[ \t]*(?:stateDiagram|classDiagram)(?:-v2)?[ \t]*;?[ \t\r]*$`)
	direction   = regexp.MustCompile(`(?m)^([ \t]*direction[ \t]+)(TB|TD|BT|LR|RL)([ \t\r]*(?:;|$))`)
)

// turned is src asking the library for the other way round, where the
// source can say which way it goes: a flowchart's header, a state or class
// diagram's direction. "" for the kinds that always go one way.
func turned(src, kind string) (string, string) {
	across := func(dir string) bool { return dir == "LR" || dir == "RL" }
	other := func(dir string) (string, string) {
		if across(dir) {
			return "TB", tr.T("(The screen is narrow; laid out top to bottom)")
		}
		return "LR", tr.T("(The screen is narrow; laid out left to right)")
	}
	switch kind {
	case "flowchart":
		m := flowHeader.FindStringSubmatchIndex(src)
		if m == nil {
			return "", ""
		}
		dir := ""
		if m[4] >= 0 {
			dir = src[m[4]:m[5]]
		}
		to, note := other(dir)
		return src[:m[3]] + " " + to + src[m[6]:], note
	case "state", "class":
		ms := direction.FindAllStringSubmatch(src, -1)
		dir := ""
		if len(ms) > 0 {
			dir = ms[len(ms)-1][2]
		}
		to, note := other(dir)
		if len(ms) > 0 {
			return direction.ReplaceAllString(src, "${1}"+to+"${3}"), note
		}
		h := graphHeader.FindStringIndex(src)
		if h == nil {
			return "", ""
		}
		return src[:h[1]] + "\ndirection " + to + src[h[1]:], note
	}
	return "", ""
}

// renderMermaid fits a diagram to width columns: one too wide is redrawn
// the other way round where its source can ask for that, the narrower
// kept. Still too wide, it is drawn whole for ← → to move (pan, docpan.go),
// else its source is shown.
func renderMermaid(src string, width int, pan bool) (*mermaidArt, string) {
	art, kind, err := renderMermaidOnce(src)
	switch {
	case err != nil:
		return nil, tr.T("Cannot draw: %s", strings.SplitN(err.Error(), "\n", 2)[0])
	case art == nil && kind == "" && strings.TrimSpace(src) != "":
		return nil, tr.T("(Diagrams of this kind are not drawn; showing the source)")
	case art == nil:
		return nil, tr.T("(Nothing in the diagram could be read; showing the source)")
	case art.width <= width:
		return art, ""
	}
	note := ""
	if alt, how := turned(src, kind); alt != "" {
		if other, _, err := renderMermaidOnce(alt); err == nil && other != nil && other.width < art.width {
			art, note = other, how
		}
	}
	switch {
	case art.width <= width:
		return art, note
	case pan && width > 0:
		return art, tr.T("(The diagram is %d columns wide: ← → move it)", art.width)
	}
	return nil, tr.T("(The diagram is %d columns wide, wider than the screen's %d; showing the source)", art.width, width)
}
