package main

import (
	"fmt"
	"slices"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// choicePrefix starts the actions of a stepChoices row's values, and of
// the rows of its page (sdk.ChoicePage).
const choicePrefix = "v:"

// stepChoices makes row a choice row of values (sdk.ChoiceRow): OK opens
// them beside it, on the one in force, or a page of them when there are
// more than its menu lists; ← and → still step to the value before or
// after it, one a press, by the actions "prev" and "next", which no menu
// lists.
func stepChoices[T comparable](row ui.Node, cur T, values []T, label func(T) string) ui.Node {
	row = sdk.ChoiceRow(row, choicePrefix, cur, values, label)
	row.Actions = append(row.Actions,
		ui.Action{ID: "next", Label: tr.T("Next"), Key: "right", Hidden: true},
		ui.Action{ID: "prev", Label: tr.T("Previous"), Key: "left", Hidden: true})
	return row
}

// chosen is the value a press on a stepChoices row picks: the one its
// action names, from the menu or the page, or for "next" and "prev" the
// one after or before cur, wrapping; false for another action.
func chosen[T comparable](action string, cur T, values []T) (T, bool) {
	if by := map[string]int{"next": 1, "prev": -1}[action]; by != 0 && len(values) > 0 {
		v, _ := step(values, cur, by)
		return v, true
	}
	for _, v := range values {
		if fmt.Sprint(choicePrefix, v) == action {
			return v, true
		}
	}
	var none T
	return none, false
}

// withCur is values with cur in front when they lack it (a value the
// system has that the row does not offer), so the menu opens on it.
func withCur[T comparable](values []T, cur T) []T {
	if slices.Contains(values, cur) {
		return values
	}
	return append([]T{cur}, values...)
}

// indexes are 0 to n-1: the values of a row whose setting is an index.
func indexes(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
