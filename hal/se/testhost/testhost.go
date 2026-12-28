// Package testhost is the applet host QEMU's images run for the selftest
// (30-nfc.md §6.3.1): one kind, a counter purse, which nfcd has no code
// for, its host cmd/phone-applet-testhost and the TSM stand-in's service
// that installs it. A phone's image has none of it
// (tools/productcheck.py refuses its package).
package testhost

import (
	"encoding/binary"
	"encoding/json"

	"github.com/kario-os/kario/hal/nfc"
	"github.com/kario-os/kario/hal/se"
	"github.com/kario-os/kario/hal/se/tsm"
)

// Kind is the counter's applet kind; Socket the host's socket in nfcd's
// run directory; DropIn the image's drop-in that names both
// (yocto/meta-phone/recipes-phone/phone-fw/files/kario-test.json).
const (
	Kind   = "kario-test-counter"
	Socket = "applet-testhost.sock"
	DropIn = "kario-test.json"
)

// Counter is a purse that counts its debits: SELECT, GET BALANCE and a
// reader's DEBIT as hal/se's purse answers them, GET COUNT (80 5E 00 00
// 04, an app's) the debits so far, the purse's personalisation. Its state
// is all it has.
type Counter struct {
	Balance int `json:"balance"`
	Debits  int `json:"debits"`
}

// Load makes a counter from its state.
func Load(state json.RawMessage) (se.Applet, error) {
	c := &Counter{}
	if err := json.Unmarshal(state, c); err != nil {
		return nil, err
	}
	return c, nil
}

// Kinds is what the host runs (se.ServeApplets).
var Kinds = map[string]se.HostedKind{Kind: {New: func() se.Applet { return &Counter{} }, Load: Load}}

func (c *Counter) Kind() string { return Kind }

func (c *Counter) State() json.RawMessage {
	raw, _ := json.Marshal(c)
	return raw
}

func (c *Counter) StoreData(data []byte, last bool) []byte {
	if !last || len(data) != 6 || data[0] != 0xC1 || data[1] != 0x04 {
		return []byte{0x6A, 0x80}
	}
	c.Balance = int(binary.BigEndian.Uint32(data[2:]))
	return nfc.SWOK
}

func (c *Counter) Process(cmd []byte, contactless bool) []byte {
	answer := func(n int) []byte { return append(binary.BigEndian.AppendUint32(nil, uint32(n)), nfc.SWOK...) }
	switch {
	case nfc.SelectAID(cmd) != nil:
		return nfc.SWOK
	case len(cmd) < 5:
		return []byte{0x67, 0x00}
	case cmd[1] == 0x5C:
		return answer(c.Balance)
	case cmd[1] == 0x5E && !contactless:
		return answer(c.Debits)
	case IsDebit(cmd, contactless):
		fare := int(binary.BigEndian.Uint32(cmd[5:9]))
		if fare > c.Balance {
			return nfc.SWInsufficient
		}
		c.Balance -= fare
		c.Debits++
		return answer(c.Balance)
	}
	return []byte{0x6D, 0x00}
}

// IsDebit is whether cmd is a reader's DEBIT, the one command that moves
// money.
func IsDebit(cmd []byte, contactless bool) bool {
	return contactless && len(cmd) >= 14 && cmd[1] == 0x54
}

// Service is the TSM stand-in's for the counter: a domain, load file,
// module and applet of its own, the purse's personalisation (5.00).
var Service = tsm.Service{
	SSD:      []byte("\xF0KARIOCD"),
	LoadFile: []byte("\xF0KARIOCK"),
	Module:   []byte("\xF0KARIOCM"),
	Applet:   []byte("\xF0KARIOCT"),
	Kind:     Kind,
	Data:     se.PurseData(500),
}
