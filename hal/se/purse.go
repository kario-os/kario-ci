package se

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"sync"

	"github.com/kario-os/kario/hal/nfc"
)

// Purse is a transit card's purse applet answering the simplified flow of
// hal/nfc's TransitGate (SELECT, GET BALANCE, DEBIT; no keys, no MACs): a
// reader debits it, an app on the phone reads the balance and tops it up
// (CREDIT). A real card takes a top-up only under the issuer's keys, sent
// from its server; here any app the access rules let through may.
type Purse struct {
	mu      sync.Mutex
	balance int
	// notice: what it tells of the reader's last debit (Notifier), until
	// told.
	notice []byte
}

// SWSecurity: security status not satisfied (a reader topping up, an app
// debiting).
var SWSecurity = []byte{0x69, 0x82}

func NewPurse(balance int) *Purse { return &Purse{balance: balance} }

// Balance is what the purse holds, in cents.
func (p *Purse) Balance() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.balance
}

// PurseKind is the purse's kind in an element's image.
const PurseKind = "purse"

func (p *Purse) Kind() string { return PurseKind }

func (p *Purse) State() json.RawMessage {
	raw, _ := json.Marshal(map[string]int{"balance": p.Balance()})
	return raw
}

// LoadPurse is the purse of a State.
func LoadPurse(state json.RawMessage) (Applet, error) {
	var st struct {
		Balance *int `json:"balance"`
	}
	if err := json.Unmarshal(state, &st); err != nil || st.Balance == nil || *st.Balance < 0 {
		return nil, errors.New("a purse's state is its balance, 0 or more cents")
	}
	return NewPurse(*st.Balance), nil
}

// Reload takes a State in place (Reloader).
func (p *Purse) Reload(state json.RawMessage) error {
	a, err := LoadPurse(state)
	if err != nil {
		return err
	}
	b := a.(*Purse).Balance()
	p.mu.Lock()
	p.balance = b
	p.mu.Unlock()
	return nil
}

// PurseData is the purse's personalisation for balance cents, the
// stand-in's own: tag 'C1', the balance in 4 bytes.
func PurseData(balance int) []byte {
	return binary.BigEndian.AppendUint32([]byte{0xC1, 0x04}, uint32(balance))
}

// StoreData takes the purse's personalisation from its security domain.
func (p *Purse) StoreData(data []byte, last bool) []byte {
	if !last || len(data) != 6 || data[0] != 0xC1 || data[1] != 0x04 {
		return []byte{0x6A, 0x80}
	}
	p.mu.Lock()
	p.balance = int(binary.BigEndian.Uint32(data[2:]))
	p.mu.Unlock()
	return append([]byte(nil), nfc.SWOK...)
}

// PurseNotice is what the purse tells after a reader's debit, the
// stand-in's own: tag 'C2', the fare and the balance after it in 4 bytes
// each.
func PurseNotice(fare, balance int) []byte {
	return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32([]byte{0xC2, 0x08}, uint32(fare)), uint32(balance))
}

// Notice is what the purse tells of the reader's last debit, once.
func (p *Purse) Notice() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.notice
	p.notice = nil
	return n
}

// Credit is the top-up command for amount cents.
func Credit(amount int) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{0x80, 0x52, 0x00, 0x00, 0x04}, uint32(amount)), 0x04)
}

func (p *Purse) Process(cmd []byte, contactless bool) []byte {
	if nfc.SelectAID(cmd) != nil {
		return append([]byte(nil), nfc.SWOK...)
	}
	if len(cmd) < 5 || cmd[0]&0x80 == 0 {
		return []byte{0x6E, 0x00}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case cmd[1] == nfc.GetBalance[1] && cmd[2] == nfc.GetBalance[2] && cmd[3] == nfc.GetBalance[3]:
	case cmd[1] == 0x54 && len(cmd) >= 14:
		if !contactless {
			return append([]byte(nil), SWSecurity...)
		}
		fare := int(binary.BigEndian.Uint32(cmd[5:9]))
		if fare > p.balance {
			return append([]byte(nil), nfc.SWInsufficient...)
		}
		p.balance -= fare
		p.notice = PurseNotice(fare, p.balance)
	case cmd[1] == 0x52 && len(cmd) >= 9:
		if contactless {
			return append([]byte(nil), SWSecurity...)
		}
		p.balance += int(binary.BigEndian.Uint32(cmd[5:9]))
	default:
		return []byte{0x6D, 0x00}
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(p.balance)), nfc.SWOK...)
}
