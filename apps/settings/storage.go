package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/kario-os/kario/apps/settings/guide"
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
	// Use: what takes the space by kind (guide.StorageKinds), the most
	// first, as the Shell counted it at UseAt (storage_count); nil before
	// a count.
	Use []struct {
		Kind  string `json:"kind"`
		Name  string `json:"name"`
		Bytes uint64 `json:"bytes"`
	} `json:"use"`
	// Apps: each installed app's package and data in the same count, its
	// caches among them, the most first.
	Apps []struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Bytes uint64 `json:"bytes"`
		Cache uint64 `json:"cache"`
	} `json:"apps"`
	UseAt *time.Time `json:"use_at"`
	// Cleaned: what the last clean-up of the caches freed; nil before one.
	Cleaned *uint64 `json:"cleaned"`
}

// useRow leads to Storage › What takes the space: the two kinds that take
// the most, as last counted.
func (p *app) useRow() ui.Node {
	var top []string
	for _, u := range p.s.Storage.Use[:min(2, len(p.s.Storage.Use))] {
		top = append(top, u.Name+" "+bytesLabel(u.Bytes))
	}
	sub := strings.Join(top, " · ")
	if sub == "" {
		sub = tr.T("Counted when you open it")
	}
	return ui.Node{Kind: ui.KindItem, ID: "use", Title: tr.T("What takes the space"), Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}
}

// useScreen is what takes the data partition's space, counted by the
// Shell as the page opens (or under a minute before): a pie, then a row
// to each kind with its size. Nothing on it takes the focus.
func (p *app) useScreen() ui.Screen {
	st := p.s.Storage
	s := ui.Screen{ID: "storeuse", Title: tr.T("What takes the space"), Busy: p.counting}
	if st.UseAt == nil {
		if p.counting {
			s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Counting…")))
		}
		return s
	}
	bytes := map[string]uint64{}
	for _, u := range st.Use {
		bytes[u.Kind] = u.Bytes
	}
	if pie := guide.StoragePie(bytes); pie != "" {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindDoc, Text: pie})
	}
	for _, u := range st.Use {
		short := guide.StorageLabel(u.Kind)
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "u:" + u.Kind, Title: u.Name, Subtitle: tr.T("\"%s\" on the chart", short), Trailing: bytesLabel(u.Bytes)})
	}
	if len(st.Apps) > 0 {
		s.Body = append(s.Body, sdk.Section(tr.T("By app")))
	}
	for _, a := range st.Apps {
		n := ui.Node{Kind: ui.KindItem, ID: "a:" + a.ID, Title: a.Name, Trailing: bytesLabel(a.Bytes)}
		if a.Cache > 0 {
			n.Subtitle = tr.T("Cache %s", bytesLabel(a.Cache))
		}
		s.Body = append(s.Body, n)
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Counted at %s: the files on the data partition, where apps, photos, messages and the system's own state are kept. Free: %s of %s.",
		st.UseAt.In(sdk.Zone()).Format("15:04"), bytesLabel(st.Free), bytesLabel(st.Total))))
	return s
}

// cleanRow cleans up the caches: what apps and the system make again when
// needed (an app's cache, its web pages', the photos' thumbnails), with
// what they took at the last count.
func (p *app) cleanRow() ui.Node {
	sub := tr.T("What apps make again when needed")
	for _, u := range p.s.Storage.Use {
		if u.Kind == "caches" {
			sub = tr.T("%s at the last count", bytesLabel(u.Bytes))
		}
	}
	if p.cleaning {
		sub = tr.T("Cleaning up…")
	}
	return ui.Node{Kind: ui.KindItem, ID: "clean", Title: tr.T("Clean up caches"), Subtitle: sub,
		Actions: []ui.Action{{ID: "clean", Label: tr.T("Clean up"), Primary: true}}}
}

// notKept tells the user the system did not keep a change: for want of
// space what the system says (its dialog, else its sentence; the app's own
// where the system cannot say), else why.
func (p *app) notKept(err error, why string) {
	if !sdk.StorageFull(err) {
		p.a.Toast(why)
		return
	}
	told, e := p.a.TellStorageFull()
	switch {
	case e != nil:
		p.a.Toast(tr.T("The phone's storage is full, so the change was not saved. Free some space in Settings › My device › Storage, then try again."))
	case !told.Shown:
		p.a.Toast(told.Text)
	}
}

// cleanUp has the Shell delete the caches (storage_clean) and says what
// that freed; the pages showing the space follow the count it makes after.
// Asked again while it runs, it does nothing more.
func (p *app) cleanUp() {
	if p.cleaning {
		return
	}
	p.cleaning = true
	p.a.Update(p.storageScreen())
	var got settings
	p.a.Go(ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingStorageClean}, &got, func(err error) {
		p.cleaning = false
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		} else {
			p.s.Storage = got.Storage
			var freed uint64
			if got.Storage.Cleaned != nil {
				freed = *got.Storage.Cleaned
			}
			p.a.Toast(tr.T("Caches cleaned up: %s freed", bytesLabel(freed)))
		}
		p.a.Update(p.useScreen())
		p.a.Update(p.storageScreen())
	})
}

// countUse asks the Shell to count what takes the space and redraws the
// pages showing it once the count is in.
func (p *app) countUse() {
	p.counting = true
	var got settings
	p.a.Go(ui.CapSettingsSet, ui.SettingArgs{Key: ui.SettingStorageCount}, &got, func(err error) {
		p.counting = false
		if err != nil {
			p.a.Toast(sdk.Reason(err))
		} else {
			p.s.Storage = got.Storage
		}
		p.a.Update(p.useScreen())
		p.a.Update(p.storageScreen())
		p.updateBackupInfo()
	})
}

func (p *app) storageAction(e sdk.ActionEvent) bool {
	switch {
	case e.Screen == "storage" && e.Node == "use":
		p.countUse()
		p.push(p.useScreen())
	case e.Screen == "storage" && e.Node == "clean":
		p.cleanUp()
	default:
		return false
	}
	return true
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
	s := ui.Screen{ID: "storage", Title: tr.T("Storage"), Busy: p.cleaning}
	if st.Total > 0 {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "free", Title: tr.T("Free"), Trailing: tr.T("%s of %s", bytesLabel(st.Free), bytesLabel(st.Total))}, p.useRow(), p.cleanRow())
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
