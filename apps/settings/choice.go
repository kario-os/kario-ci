package main

import (
	"fmt"

	"github.com/kario-os/kario/ui"
)

// choiceActions are a row's values to choose from, prefix and value as
// each one's ID, the one in force checked. None is primary: OK (or a tap)
// opens the row's menu on the value in force, and the row's trailing text
// says it (report 017b §4.3). Long lists (theme, language, region, time
// zone) stay pages.
func choiceActions(prefix string, cur int, values []int, label func(int) string) []ui.Action {
	acts := make([]ui.Action, 0, len(values))
	for _, v := range values {
		acts = append(acts, ui.Action{ID: fmt.Sprint(prefix, v), Label: label(v), Checked: v == cur})
	}
	return acts
}
