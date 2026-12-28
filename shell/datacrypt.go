package shell

import (
	"errors"

	"github.com/kario-os/kario/datacrypt"
	"github.com/kario-os/kario/ui"
)

// The move into encryption (43-phone-partitions.md §11.9). On a board that
// encrypts its user data, a data partition made before it did stays
// unencrypted until the owner asks, in Settings, after the system's own
// confirmation: the request goes into the persistent area and a later
// restart moves the directories into their classes (package datacrypt),
// but those of the credential class under the lock-screen PIN, which the
// Shell moves at the first unlock (credential.go).
// The page shows where that stands; it is not there on a board that does
// not encrypt (no phone-datakeys at this boot) nor on a data partition
// made encrypted.

// dataCryptView is settings.get's "datacrypt".
type dataCryptView struct {
	// State is one of ui.DataCrypt*.
	State string `json:"state"`
	// Refused: why this start did not move (ui.DataCryptTrial...); Need
	// and Free in bytes where there was no room.
	Refused string `json:"refused,omitempty"`
	Need    int64  `json:"need,omitempty"`
	Free    int64  `json:"free,omitempty"`
	// Left: the directories still to move, as the list names them;
	// Stopped: the one whose move a restart cut short.
	Left    []string `json:"left,omitempty"`
	Stopped string   `json:"stopped,omitempty"`
	// Asked and Done: Unix seconds; Trimmed: the data file system was
	// trimmed when the move was done.
	Asked   int64 `json:"asked,omitempty"`
	Done    int64 `json:"done,omitempty"`
	Trimmed bool  `json:"trimmed,omitempty"`
	// Restart: a restart now would move the data or go on with it, so
	// datacrypt_restart is taken (the page's "Restart now"); not where a
	// start refused because of the system slots, which a restart does
	// not change.
	Restart bool `json:"restart,omitempty"`
}

func (c *Core) dataKernel() datacrypt.Kernel {
	if c.cfg.DataKernel != nil {
		return c.cfg.DataKernel
	}
	return datacrypt.Linux{}
}

// dataCrypt is where the move stands; nil where the page has nothing to
// ask or show.
func (c *Core) dataCrypt() *dataCryptView {
	if c.cfg.PersistDir == "" || !datacrypt.Started(c.cfg.RunDir) {
		return nil
	}
	m, err := datacrypt.ReadMove(c.dataKernel(), c.cfg.StateDir, c.cfg.PersistDir, datacrypt.Classes())
	if err != nil {
		c.log.Printf("datacrypt: %v", err)
		return nil
	}
	v := &dataCryptView{Refused: m.Refused, Need: m.Need, Free: m.Free, Left: m.Left, Stopped: m.Stopped}
	if m.Requested {
		v.Asked = m.At.Unix()
	}
	switch {
	case m.Requested && m.Refused != "":
		v.State = ui.DataCryptRefused
	case m.Requested && !m.Plain:
		v.State = ui.DataCryptMoving
	case m.Requested:
		v.State = ui.DataCryptRequested
	case m.Plain:
		v.State = ui.DataCryptAsk
	case !m.Done.IsZero():
		v.State, v.Done, v.Trimmed = ui.DataCryptDone, m.Done.Unix(), m.Trimmed
	default:
		return nil
	}
	v.Restart = v.State == ui.DataCryptRequested || v.State == ui.DataCryptMoving ||
		v.State == ui.DataCryptRefused && (v.Refused == ui.DataCryptTune2fs || v.Refused == ui.DataCryptRoom)
	return v
}

// dataCryptSetting is settings.set datacrypt_move and datacrypt_restart;
// false for another key.
func (c *Core) dataCryptSetting(args ui.SettingArgs, done func(error)) bool {
	if args.Key != ui.SettingDataCryptMove && args.Key != ui.SettingDataCryptRestart {
		return false
	}
	v := c.dataCrypt()
	switch {
	case args.Key == ui.SettingDataCryptMove && v != nil && v.State == ui.DataCryptAsk:
		c.confirmDataCrypt(done)
	case args.Key == ui.SettingDataCryptRestart && v != nil && v.Restart:
		c.confirmDataCryptRestart(done)
	default:
		done(errors.New(tr.T("Not available on this phone")))
	}
	return true
}

// confirmDataCryptRestart asks again as the power menu's restart does,
// then restarts the same way.
func (c *Core) confirmDataCryptRestart(done func(error)) {
	text := tr.T("Restart the phone?") + "\n" +
		tr.T("As it starts, the phone moves its data into encrypted folders; that start takes longer, and nothing is erased.")
	c.pushOverlay(&confirmOverlay{text: text, yes: tr.T("Restart"), no: tr.T("Cancel"),
		onYes: func() {
			c.log.Printf("datacrypt: restarting to move the data into encryption, as the owner asked")
			done(nil)
			c.powerOff("reboot")
		},
		onNo: func() { done(errors.New(ui.ErrCancelled)) }})
}

// confirmDataCrypt is the system's own confirmation: keys from a computer
// cannot answer it.
func (c *Core) confirmDataCrypt(done func(error)) {
	text := tr.T("Encrypt the data on this phone?") + "\n" +
		tr.T("At the next restart the phone starts moving what it keeps (apps and their data, messages, photos and files, settings) into encrypted folders; that restart takes longer, and nothing is erased. This cannot be undone.") + "\n" +
		tr.T("Once everything is moved, the phone trims its flash memory: what it kept before is discarded there. Where the flash cannot be trimmed, that may stay readable, unencrypted, until the phone is reset.")
	c.pushOverlay(&confirmOverlay{text: text, trust: true, yes: tr.T("Encrypt"),
		onYes: func() {
			if err := datacrypt.RequestMove(c.cfg.PersistDir); err != nil {
				c.log.Printf("datacrypt: the request: %v", err)
				done(errors.New(tr.T("The request could not be saved: %v", err)))
				return
			}
			c.log.Printf("datacrypt: the owner asked to move the data into encryption at the next restart")
			done(nil)
		},
		onNo: func() { done(errors.New(ui.ErrCancelled)) }})
}
