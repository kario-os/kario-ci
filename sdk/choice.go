package sdk

import (
	"fmt"

	"github.com/kario-os/kario/ui"
)

// Choices are the actions of a choice row (22-developer-api.md §3), a row
// to pick one of a few values by: one per value, its ID prefix and the
// value, its label label(value), the one in force (cur) checked, none
// primary. OK or a tap on the row opens them in a menu beside it, on the
// one in force; the menu key opens the Options menu with them. Its
// trailing text should say the value in force (ChoiceRow does).
func Choices[T comparable](prefix string, cur T, values []T, label func(T) string) []ui.Action {
	acts := make([]ui.Action, 0, len(values))
	for _, v := range values {
		acts = append(acts, ui.Action{ID: fmt.Sprint(prefix, v), Label: label(v), Checked: v == cur})
	}
	return acts
}

// ChoiceRow makes row a choice row of values: its trailing text, unless
// it has one, the value in force, and its actions Choices; or, of more
// values than the menu beside it lists (ui.ChoiceMenuMax), Open, which
// the app answers with ChoicePage.
func ChoiceRow[T comparable](row ui.Node, prefix string, cur T, values []T, label func(T) string) ui.Node {
	if row.Trailing == "" {
		row.Trailing = label(cur)
	}
	if len(values) > ui.ChoiceMenuMax {
		row.Actions = []ui.Action{Open(row.Title)}
	} else {
		row.Actions = Choices(prefix, cur, values, label)
	}
	return row
}

// ChoicePage is the page of a choice row of more values (ChoiceRow), ID
// id, titled title: a row for each value, the one in force ticked and
// focused; OK on one sends the action its value has in Choices (prefix and
// the value), so one handler takes either and pops the page if on it.
func ChoicePage[T comparable](id, title, prefix string, cur T, values []T, label func(T) string) ui.Screen {
	s := ui.Screen{ID: id, Title: title}
	for _, v := range values {
		vid := fmt.Sprint(prefix, v)
		n := ui.Node{Kind: ui.KindItem, ID: vid, Title: label(v), Role: ui.RoleRadio, Actions: []ui.Action{{ID: vid, Label: label(v), Primary: true}}}
		if v == cur {
			n.Trailing, n.Checked, s.Focus = "✓", true, vid
		}
		s.Body = append(s.Body, n)
	}
	return s
}
