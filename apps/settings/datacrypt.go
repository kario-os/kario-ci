package main

import (
	"slices"
	"strings"
	"time"

	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// Settings › Privacy and security › Data encryption
// (43-phone-partitions.md §11.9): on a board that encrypts its user data,
// a data partition made before it did stays unencrypted until the owner
// asks here. The system confirms on its own screen (settings.set
// datacrypt_move) and a later restart moves the data; the page then says
// where that stands, and offers that restart where it would move the data
// (datacrypt_restart, the system asking again as for the power menu's).
// Not there where settings.get has no "datacrypt".

// dataCryptInfo is settings.get's "datacrypt".
type dataCryptInfo struct {
	DataCrypt *struct {
		State   string   `json:"state"`
		Refused string   `json:"refused"`
		Need    uint64   `json:"need"`
		Free    uint64   `json:"free"`
		Left    []string `json:"left"`
		Stopped string   `json:"stopped"`
		Asked   int64    `json:"asked"`
		Done    int64    `json:"done"`
		Trimmed bool     `json:"trimmed"`
		Restart bool     `json:"restart"`
	} `json:"datacrypt"`
}

func (p *app) dataCryptRow() (ui.Node, bool) {
	d := p.s.DataCrypt
	if d == nil {
		return ui.Node{}, false
	}
	sub := map[string]string{
		ui.DataCryptAsk:       tr.T("Not encrypted: saved before this phone encrypted its data"),
		ui.DataCryptRequested: tr.T("Encrypting starts at the next restart"),
		ui.DataCryptRefused:   tr.T("Not encrypted at the last start"),
		ui.DataCryptMoving:    tr.T("Being encrypted"),
		ui.DataCryptDone:      tr.T("Encrypted"),
	}[d.State]
	return ui.Node{Kind: ui.KindItem, ID: "datacrypt", Title: tr.T("Data encryption"), Subtitle: sub, Actions: []ui.Action{sdk.Open(tr.T("Open"))}}, true
}

func (p *app) dataCryptScreen() ui.Screen {
	s := ui.Screen{ID: "datacrypt", Title: tr.T("Data encryption")}
	d := p.s.DataCrypt
	if d == nil {
		s.Body = append(s.Body, sdk.Styled(ui.StyleDim, tr.T("Not available on this phone")))
		return s
	}
	text := func(l string) { s.Body = append(s.Body, sdk.Text(l)) }
	switch d.State {
	case ui.DataCryptAsk:
		text(tr.T("The data on this phone was saved before the phone encrypted the data it keeps, and stays unencrypted until you ask."))
		text(tr.T("The phone moves apps and their data, messages, photos and files, and settings into encrypted folders, starting at a restart. Nothing is erased; that restart takes longer and needs as much free space as the largest folder."))
	case ui.DataCryptRequested:
		text(tr.T("Asked %s: encrypting the data starts at the next restart.", dataCryptTime(d.Asked)))
	case ui.DataCryptRefused:
		text(tr.T("Asked %s. At the last start the data was not encrypted:", dataCryptTime(d.Asked)))
		text(dataCryptRefusal(d.Refused, d.Need, d.Free))
	case ui.DataCryptMoving:
		text(tr.T("Being encrypted: some folders are moved, the rest are still to move. Until then they stay unencrypted and work as before."))
	case ui.DataCryptDone:
		text(tr.T("The data on this phone is encrypted, since %s.", dataCryptTime(d.Done)))
	}
	if d.Stopped != "" {
		text(tr.T("A restart cut short moving “%s”; the phone goes on with it at the next restart.", folderNames([]string{d.Stopped})[0]))
	}
	if len(d.Left) > 0 {
		s.Body = append(s.Body, sdk.Section(tr.T("Folders still to move")), sdk.Text(strings.Join(folderNames(d.Left), tr.T(", "))))
	}
	warning := tr.T("Once everything is moved, the phone trims its flash memory: what it kept before is discarded there. Where the flash cannot be trimmed, that may stay readable, unencrypted, until the phone is reset.")
	switch {
	case d.State == ui.DataCryptDone && d.Trimmed:
		warning = tr.T("When the move was done, the phone trimmed its flash memory: what it kept before, unencrypted, was discarded there.")
	case d.State == ui.DataCryptDone:
		warning = tr.T("This phone's flash memory could not be trimmed: what the phone kept before may stay readable there, unencrypted, until the phone is reset.")
	}
	s.Body = append(s.Body, sdk.Styled(ui.StyleDim, warning))
	if d.State == ui.DataCryptAsk {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "encrypt", Title: tr.T("Encrypt the data"), Subtitle: tr.T("The system asks you to confirm; encrypting starts at the next restart"),
			Actions: []ui.Action{{ID: "encrypt", Label: tr.T("Encrypt"), Primary: true}}})
	}
	if d.Restart {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "restart", Title: tr.T("Restart now"), Subtitle: tr.T("The system asks you to confirm; that start takes longer"),
			Actions: []ui.Action{{ID: "restart", Label: tr.T("Restart"), Primary: true}}})
	}
	return s
}

// dataCryptRefusal says why a start did not move, in the owner's words.
func dataCryptRefusal(why string, need, free uint64) string {
	switch why {
	case ui.DataCryptTrial:
		return tr.T("The phone had just been updated and was trying the new system. It goes on at a restart once the update is kept.")
	case ui.DataCryptOther:
		return tr.T("The phone's other system, the one an update falls back to, cannot read encrypted folders. It goes on at a restart once both can, after the next system update.")
	case ui.DataCryptTune2fs:
		return tr.T("The storage could not be made ready for encrypted folders. The phone tries again at the next restart.")
	case ui.DataCryptRoom:
		return tr.T("Not enough free space: moving the largest folder needs %s and %s was free. Free up space, then restart the phone.", bytesLabel(need), bytesLabel(free))
	}
	return tr.T("The phone tries again at the next restart.")
}

func dataCryptTime(at int64) string {
	return time.Unix(at, 0).In(sdk.Zone()).Format("2006-01-02 15:04")
}

// folderNames are listed directories (datacrypt/classes.txt) in the
// owner's words, each name once, in the list's order; phone-datakeys
// status keeps the list's names. A directory the table lacks goes by its
// own name, without the "../" of one beside the state directory.
func folderNames(dirs []string) []string {
	words := map[string]string{}
	for _, g := range []struct {
		name string
		dirs []string
	}{
		{tr.T("Apps"), []string{"packages", "trust", "store", "mpstore", "apps", "web", "jscache"}},
		{tr.T("Photos and videos"), []string{"media"}},
		{tr.T("Files"), []string{"files"}},
		{tr.T("Messages"), []string{"smsd"}},
		{tr.T("Calls"), []string{"telephony"}},
		{tr.T("Settings"), []string{"shell", "profile.d"}},
		{tr.T("Keyboard dictionary"), []string{"ime"}},
		{tr.T("Keys and passwords"), []string{"keystore/de", "keystore/ce"}},
		{tr.T("Wi-Fi networks"), []string{"../iwd"}},
		{tr.T("Bluetooth devices"), []string{"../bluetooth"}},
		{tr.T("NFC and cards"), []string{"nfc", "sim-card"}},
		{tr.T("Push notifications"), []string{"pushd", "pushgw", "pushgw-tls"}},
		{tr.T("Backups"), []string{"backups"}},
		{tr.T("Problem reports"), []string{"reports", "crashes"}},
		{tr.T("Developer tools"), []string{"devstore", "developer", "dev", "devkeys"}},
	} {
		for _, d := range g.dirs {
			words[d] = g.name
		}
	}
	var out []string
	for _, d := range dirs {
		w, ok := words[d]
		if !ok {
			w = strings.TrimPrefix(d, "../")
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// dataCryptAction handles the page's actions; false for the rest.
func (p *app) dataCryptAction(e sdk.ActionEvent) bool {
	switch {
	case onMenu(e.Screen) && e.Node == "datacrypt":
		p.push(p.dataCryptScreen())
	case e.Screen == "datacrypt" && e.Node == "encrypt":
		p.dataCryptAsk(ui.SettingDataCryptMove)
	case e.Screen == "datacrypt" && e.Node == "restart":
		p.dataCryptAsk(ui.SettingDataCryptRestart)
	default:
		return false
	}
	return true
}

// dataCryptAsk sends the setting, the system confirming on its screen; the
// page follows the answer, without a word where the owner backed out.
func (p *app) dataCryptAsk(key string) {
	p.a.Go(ui.CapSettingsSet, ui.SettingArgs{Key: key}, &p.s, func(err error) {
		if err != nil && !ui.Cancelled(err) {
			p.a.Toast(sdk.Reason(err))
		}
		p.updateMenu()
		p.a.Update(p.dataCryptScreen())
	})
}
