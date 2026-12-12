package main

import (
	"fmt"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// storageInfo is settings.get's storage: the data partition's free and
// total bytes, its level (0 space enough, 1 low, 2 full) and the last
// check of it after an unclean shutdown that repaired files or could not
// repair it (absent: none). At: when the user was told (Unix seconds, 0
// not known); Lost: how many went into lost+found (-1 not known).
type storageInfo struct {
	Free      uint64 `json:"free"`
	Total     uint64 `json:"total"`
	Level     int    `json:"level"`
	DataCheck *struct {
		Result string `json:"result"`
		At     int64  `json:"at"`
		Lost   int    `json:"lost"`
	} `json:"data_check"`
}

func (p *app) storageItem() ui.Node {
	st := p.s.Storage
	sub := ""
	if st.Total > 0 {
		sub = tr.T("%s free of %s", bytesLabel(st.Free), bytesLabel(st.Total))
	}
	if st.DataCheck != nil && st.DataCheck.Result == "unrepaired" {
		sub = tr.T("The storage has errors")
	}
	return ui.Node{Kind: ui.KindItem, ID: "storage", Title: tr.T("Storage"), Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

// storageScreen is Settings › My device › Storage, where the notices of
// the space running out and of the data check lead.
func (p *app) storageScreen() ui.Screen {
	st := p.s.Storage
	s := ui.Screen{ID: "storage", Title: tr.T("Storage")}
	if st.Total > 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "free", Title: tr.T("Free"), Trailing: tr.T("%s of %s", bytesLabel(st.Free), bytesLabel(st.Total))})
	}
	switch st.Level {
	case 1:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Running out. Delete photos, files or apps you no longer need.")))
	case 2:
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Full: photos, messages and app data are no longer saved. Delete photos, files or apps you no longer need.")))
	}
	d := st.DataCheck
	if d == nil {
		return s
	}
	s.Body = append(s.Body, sdk.Section(tr.T("Last unexpected shutdown")))
	when := tr.T("The phone switched off without shutting down (a crash, a forced restart or the battery). As it started again, it checked its storage.")
	if d.At > 0 {
		when = tr.T("The phone switched off without shutting down (a crash, a forced restart or the battery). As it started again, %s, it checked its storage.",
			time.Unix(d.At, 0).In(sdk.Zone()).Format("01-02 15:04"))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, when))
	result, todo := tr.T("Repaired"), tr.T("Nothing to do.")
	if d.Result == "unrepaired" {
		result, todo = tr.T("Not repaired"), tr.T("Back up what matters to you: the storage still has errors.")
	}
	s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "datacheck", Title: tr.T("The check"), Trailing: result})
	if d.Lost >= 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "lostfound", Title: tr.T("Moved to lost+found"), Trailing: fmt.Sprint(d.Lost)})
	}
	if d.Lost > 0 {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Files the check found without their folder are kept in lost+found, where no app looks: a photo, a message or an app's data may be missing.")))
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, todo))
	return s
}
