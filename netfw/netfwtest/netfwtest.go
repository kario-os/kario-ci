// Package netfwtest stands in for the kernel's nf_tables in the tests of
// netfw and of its users: it takes every transaction but one using what
// it lacks, which it refuses whole as the kernel does, and keeps what it
// was sent.
package netfwtest

import (
	"encoding/binary"
	"io"
	"slices"
	"sync"
	"syscall"

	"github.com/google/nftables"
	"github.com/mdlayher/netlink"
	"github.com/mdlayher/netlink/nltest"
	"golang.org/x/sys/unix"
)

// Kernel is nf_tables. Lacks are the expressions it has no module for:
// "counter" (its counter objects with it: NFT_COUNTER before Linux 5.17),
// "objref" (NFT_OBJREF before 6.2); a transaction using one is refused
// with ENOENT. Refuse refuses every transaction (EOPNOTSUPP: no nf_tables;
// EPERM: not root).
type Kernel struct {
	Lacks  []string
	Refuse syscall.Errno

	mu   sync.Mutex
	sent []Batch
}

// Batch is a transaction the kernel was sent, and whether it refused it.
type Batch struct {
	Msgs    []Msg
	Refused bool
}

// Msg is one change of a transaction.
type Msg struct {
	Type  int // unix.NFT_MSG_NEWRULE, …
	Table string
	// Chain is a chain's, a rule's or a flush's (a rule deletion without
	// a handle); Exprs are a rule's expressions by name; Obj is an
	// object's type (unix.NFT_OBJECT_COUNTER, …).
	Chain string
	Exprs []string
	Obj   uint32
}

// Conn is a connection to the kernel.
func (k *Kernel) Conn() *nftables.Conn {
	// New dials, and so can fail, only for a lasting connection.
	c, _ := nftables.New(nftables.WithTestDial(k.dial))
	return c
}

// Batches are the transactions the kernel was sent, in order.
func (k *Kernel) Batches() []Batch {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.sent)
}

// Took counts the transactions the kernel took.
func (k *Kernel) Took() int {
	n := 0
	for _, b := range k.Batches() {
		if !b.Refused {
			n++
		}
	}
	return n
}

func (k *Kernel) dial(req []netlink.Message) ([]netlink.Message, error) {
	if len(req) == 0 {
		return nil, io.EOF
	}
	if req[0].Header.Type != netlink.HeaderType(unix.NFNL_MSG_BATCH_BEGIN) {
		// A listing: the tables hold nothing.
		return nil, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	var b Batch
	refused := -1
	for i, m := range req[1 : len(req)-1] {
		msg := parse(m)
		b.Msgs = append(b.Msgs, msg)
		if refused < 0 && (k.Refuse != 0 || k.lacks(msg)) {
			refused = i + 1
		}
	}
	b.Refused = refused >= 0
	k.sent = append(k.sent, b)
	switch {
	case k.Refuse != 0:
		return nltest.Error(int(k.Refuse), req[refused:])
	case b.Refused:
		return nltest.Error(int(unix.ENOENT), req[refused:])
	}
	return nil, nil
}

func (k *Kernel) lacks(m Msg) bool {
	if m.Type == unix.NFT_MSG_NEWOBJ && m.Obj == unix.NFT_OBJECT_COUNTER && slices.Contains(k.Lacks, "counter") {
		return true
	}
	return slices.ContainsFunc(m.Exprs, func(e string) bool { return slices.Contains(k.Lacks, e) })
}

// parse reads what the tests look at; the attribute numbers are the
// same for a table, a chain, a rule and an object up to their names.
func parse(m netlink.Message) Msg {
	out := Msg{Type: int(m.Header.Type & 0xff)}
	if len(m.Data) < 4 {
		return out
	}
	ad, err := netlink.NewAttributeDecoder(m.Data[4:])
	if err != nil {
		return out
	}
	ad.ByteOrder = binary.BigEndian
	for ad.Next() {
		switch t := ad.Type(); {
		case t == unix.NFTA_TABLE_NAME:
			out.Table = ad.String()
		case (out.Type == unix.NFT_MSG_NEWCHAIN || out.Type == unix.NFT_MSG_DELCHAIN) && t == unix.NFTA_CHAIN_NAME,
			(out.Type == unix.NFT_MSG_NEWRULE || out.Type == unix.NFT_MSG_DELRULE) && t == unix.NFTA_RULE_CHAIN:
			out.Chain = ad.String()
		case out.Type == unix.NFT_MSG_NEWOBJ && t == unix.NFTA_OBJ_TYPE:
			out.Obj = ad.Uint32()
		case out.Type == unix.NFT_MSG_NEWRULE && t == unix.NFTA_RULE_EXPRESSIONS:
			ad.Nested(func(list *netlink.AttributeDecoder) error {
				for list.Next() {
					list.Nested(func(e *netlink.AttributeDecoder) error {
						for e.Next() {
							if e.Type() == unix.NFTA_EXPR_NAME {
								out.Exprs = append(out.Exprs, e.String())
							}
						}
						return nil
					})
				}
				return nil
			})
		}
	}
	return out
}
