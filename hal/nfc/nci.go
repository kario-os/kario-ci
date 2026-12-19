package nfc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"
)

// NCI is a controller spoken to in NCI (the NFC Forum's NFC Controller
// Interface, 1.0 and 2.0), the language of NXP's SN220 and PN7160 (NCI
// 2.0) and PN553 (NCI 1.0) class controllers, on a raw NCI device: NXP's
// nxpnfc or pn5xx_i2c drivers hand each packet through read and write, as
// Android's NCI stack uses them. Mainline Linux's nxp-nci driver keeps
// NCI in the kernel (net/nfc) instead, which does not offer host card
// emulation to userspace. Not run on a controller yet: the framing and
// the commands are checked against a fake controller only. Observe mode
// needs a vendor extension (Android's proprietary NCI messages), which
// is not here: Info().Observe is false. The secure elements are the
// NFCEEs the controller lists that speak APDUs, named by their IDs
// (eeNames); readers reach them through the routing table, the host has
// no channel of its own to them.
type NCI struct {
	rw      io.ReadWriteCloser
	ev      chan Event
	rsp     chan Packet
	resetNt chan Packet
	deactNt chan Packet
	readAct chan Activation
	cmdMu   sync.Mutex
	opMu    sync.Mutex
	mu      sync.Mutex
	version byte
	info    Info
	// maxCtrl is the most payload a command may carry (CORE_INIT_RSP's
	// Max Control Packet Payload Size).
	maxCtrl int
	// The listen-mode connection: its largest data payload, credits and
	// a command arriving in segments.
	maxData int
	credits int
	credit  chan struct{}
	partial []byte
	// oversize: the command being reassembled is over MaxAPDU.
	oversize bool
	id       *Identity
	// discovering: RF discovery is running (RF_DEACTIVATE stops it).
	discovering bool
	// offRouted: the routing table written last has entries for the phone
	// switched off or its battery off (setRouting).
	offRouted bool
	// ees are the NFCEEs enabled as secure elements, in the order the
	// controller listed them (set once, before NewNCI returns); eeNt and
	// modeNt their NFCEE_DISCOVER_NTFs and NFCEE_MODE_SET_NTF. power is
	// the phone's state (SetPowerState).
	ees    []namedEE
	eeNt   chan Packet
	modeNt chan Packet
	power  PowerState
}

// namedEE is an NFCEE enabled as the secure element name.
type namedEE struct {
	id   byte
	name string
}

// Message types, the header's MT.
const (
	MTData = 0
	MTCmd  = 1
	MTRsp  = 2
	MTNtf  = 3
)

// Groups and opcodes used here.
const (
	GIDCore = 0x0
	GIDRF   = 0x1
	GIDEE   = 0x2

	OIDCoreReset         = 0x00
	OIDCoreInit          = 0x01
	OIDCoreSetConfig     = 0x02
	OIDCoreConnCredits   = 0x06
	OIDCorePowerSubState = 0x09

	OIDRFListenRouting = 0x01
	OIDRFDiscover      = 0x03
	OIDRFIntfActivated = 0x05
	OIDRFDeactivate    = 0x06
	OIDRFFieldInfo     = 0x07
	OIDRFEEAction      = 0x09

	OIDEEDiscover = 0x00
	OIDEEModeSet  = 0x01
)

// NFCEEs (NCI 2.0 §10): the status NFCEE_DISCOVER_NTF reports, the APDU
// protocol a secure element speaks, NFCEE_MODE_SET's enable, and
// RF_NFCEE_ACTION_NTF's triggers: a SELECT of an AID routed to one, a
// reader sent to one by its RF protocol or RF technology (the data is
// that protocol's or technology's value), and an applet in one telling
// the host what it did, its data that of ETSI TS 102 622's
// EVT_TRANSACTION (the AID in tag 81, its parameters in tag 82).
const (
	EEEnabled         = 0x00
	EEDisabled        = 0x01
	EERemoved         = 0x02
	EEProtoAPDU       = 0x00
	EEModeEnable      = 0x01
	EETriggerSelect   = 0x00
	EETriggerProtocol = 0x01
	EETriggerTech     = 0x02
	EETriggerAppInit  = 0x10
	EETagAID          = 0x81
	EETagParameters   = 0x82
)

// eeNames are the secure elements by the NFCEE IDs a manufacturer's
// controllers give them (NCI's manufacturer ID is ISO/IEC 7816-6's: 04
// NXP, 02 STMicroelectronics), as their Android configurations route to
// them: NXP's SN220 reference libnfc-nxp.conf (OFFHOST_ROUTE_ESE={C0},
// OFFHOST_ROUTE_UICC={80:81}), ST's AOSP libnfc-hal-st.conf (eSE 82,
// UICC 81 and 85). Another controller's first NFCEE speaking APDUs is
// ESE1; one not named here is "NFCEE" and its ID, which no card names.
var eeNames = map[byte]map[byte]string{
	0x04: {0xC0: ESE1, 0x80: SIM1, 0x81: SIM2},
	0x02: {0x82: ESE1, 0x81: SIM1, 0x85: SIM2},
}

// eeName is what the manufacturer's controller's NFCEE id is called, with
// named elements enabled before it.
func eeName(manufacturer, id byte, named int) string {
	if names, ok := eeNames[manufacturer]; ok {
		if n, ok := names[id]; ok {
			return n
		}
	} else if named == 0 {
		return ESE1
	}
	return fmt.Sprintf("NFCEE %02X", id)
}

// Configuration parameters: RF field notifications and the listen-mode
// NFC-A identity (NFCID1 is the UID; an empty one makes the controller
// pick a random one; SEL_RES is the SAK, 0x20 for ISO-DEP).
const (
	CfgRFFieldInfo = 0x80
	CfgLASelInfo   = 0x32
	CfgLANFCID1    = 0x33
)

// RF technologies and modes for RF_DISCOVER.
const (
	PollA   = 0x00
	PollB   = 0x01
	ListenA = 0x80
	ListenB = 0x81
	ListenF = 0x82
)

// RF interfaces and protocols in RF_INTF_ACTIVATED_NTF.
const (
	IntfFrame      = 0x01
	IntfISODep     = 0x02
	ProtoISODep    = 0x04
	DeactIdle      = 0x00
	DeactSleep     = 0x01
	DeactDiscovery = 0x03
)

// Routing: entries by technology, protocol, AID or (NCI 2.0) system code,
// each to a route (the device host, 0x00, or an NFCEE) in power states
// (Powers). The host's entries apply in every switched-on state: the host
// applies the lock and screen rules to its cards itself, and the
// controller's interrupt wakes a suspended host (WakeSource). NCI 1.0
// knows no sub-states of "switched on". TechA is NFC-A in a technology
// entry.
const (
	RouteTech              = 0x00
	RouteProto             = 0x01
	RouteAID               = 0x02
	RouteSystemCode        = 0x03
	RouteDH                = 0x00
	PowerSwitchedOn Powers = 0x01
	TechA                  = 0x00
)

// Packet is one NCI packet: a control message (command, response,
// notification: GID and OID) or data on a logical connection. PBF: more
// segments of the same message follow.
type Packet struct {
	MT      byte
	PBF     bool
	GID     byte
	OID     byte
	Conn    byte
	Payload []byte
}

func (p Packet) Bytes() []byte {
	b0, b1 := p.MT<<5, byte(0)
	if p.PBF {
		b0 |= 0x10
	}
	if p.MT == MTData {
		b0 |= p.Conn & 0x0F
	} else {
		b0 |= p.GID & 0x0F
		b1 = p.OID & 0x3F
	}
	return append([]byte{b0, b1, byte(len(p.Payload))}, p.Payload...)
}

// ParsePacket reads one packet from its bytes.
func ParsePacket(b []byte) (Packet, error) {
	if len(b) < 3 || len(b) != 3+int(b[2]) {
		return Packet{}, fmt.Errorf("nci: a packet of %d bytes", len(b))
	}
	p := Packet{MT: b[0] >> 5 & 7, PBF: b[0]&0x10 != 0, Payload: append([]byte(nil), b[3:]...)}
	if p.MT == MTData {
		p.Conn = b[0] & 0x0F
	} else {
		p.GID, p.OID = b[0]&0x0F, b[1]&0x3F
	}
	return p, nil
}

// ReadPacket reads a header, then its payload, as the NCI drivers want.
func ReadPacket(r io.Reader) (Packet, error) {
	h := make([]byte, 3)
	if _, err := io.ReadFull(r, h); err != nil {
		return Packet{}, err
	}
	b := append(h, make([]byte, h[2])...)
	if _, err := io.ReadFull(r, b[3:]); err != nil {
		return Packet{}, err
	}
	return ParsePacket(b)
}

func cmd(gid, oid byte, payload ...byte) Packet {
	return Packet{MT: MTCmd, GID: gid, OID: oid, Payload: payload}
}

// CoreReset resets the controller, keeping its configuration or not.
func CoreReset(keep bool) Packet {
	if keep {
		return cmd(GIDCore, OIDCoreReset, 0x00)
	}
	return cmd(GIDCore, OIDCoreReset, 0x01)
}

// CoreInit: NCI 2.0 adds two bytes of features to enable (none here).
func CoreInit(v2 bool) Packet {
	if v2 {
		return cmd(GIDCore, OIDCoreInit, 0x00, 0x00)
	}
	return cmd(GIDCore, OIDCoreInit)
}

// routingAt is where Max Routing Table Size is in a CORE_INIT_RSP's
// payload (status first), len(pl) for one cut short before it. After the
// status and the four octets of features, NCI 2.0 has Max Logical
// Connections, then the size (two octets, least significant first); 1.0
// lists the RF interfaces first (their count and one octet each). Max
// Control Packet Payload Size follows the size on both; 1.0 then has Max
// Size for Large Parameters (two octets) and the Manufacturer ID, which
// 2.0 gives in CORE_RESET_NTF instead.
func routingAt(pl []byte, v2 bool) int {
	switch {
	case v2:
		return 6
	case len(pl) < 6:
		return len(pl)
	}
	return 7 + int(pl[5])
}

// MaxRoutingSize is the Max Routing Table Size a CORE_INIT_RSP's payload
// gives, 0 for one cut short.
func MaxRoutingSize(pl []byte, v2 bool) int {
	at := routingAt(pl, v2)
	if len(pl) < at+2 {
		return 0
	}
	return int(pl[at]) | int(pl[at+1])<<8
}

// MaxControlSize is the Max Control Packet Payload Size a CORE_INIT_RSP's
// payload gives: the most payload a command may carry; 255, the most a
// packet holds, for one cut short or giving 0.
func MaxControlSize(pl []byte, v2 bool) int {
	at := routingAt(pl, v2) + 2
	if len(pl) <= at || pl[at] == 0 {
		return 255
	}
	return int(pl[at])
}

// InitManufacturer is the Manufacturer ID an NCI 1.0 CORE_INIT_RSP's
// payload gives, 0 (no maker named in eeNames) for one cut short.
func InitManufacturer(pl []byte) byte {
	at := routingAt(pl, false) + 5
	if len(pl) <= at {
		return 0
	}
	return pl[at]
}

// InitPowerStates are the power states besides switched on a CORE_INIT_RSP's
// payload says the controller supports, in the third octet of its NFCC
// Features (right after the status, on both versions): battery off (b0),
// switched off (b1) and, NCI 2.0 only (RFU on 1.0), the switched-on
// sub-states (b2). None for a response cut short before the features end.
func InitPowerStates(pl []byte, v2 bool) (off, battery, sub bool) {
	if len(pl) < 5 {
		return false, false, false
	}
	return pl[3]&0x02 != 0, pl[3]&0x01 != 0, v2 && pl[3]&0x04 != 0
}

type Param struct {
	ID    byte
	Value []byte
}

func CoreSetConfig(ps ...Param) Packet {
	pl := []byte{byte(len(ps))}
	for _, p := range ps {
		pl = append(append(pl, p.ID, byte(len(p.Value))), p.Value...)
	}
	return cmd(GIDCore, OIDCoreSetConfig, pl...)
}

// RFDiscover starts discovery in these modes, each every period.
func RFDiscover(modes ...byte) Packet {
	pl := []byte{byte(len(modes))}
	for _, m := range modes {
		pl = append(pl, m, 0x01)
	}
	return cmd(GIDRF, OIDRFDiscover, pl...)
}

func RFDeactivate(t byte) Packet { return cmd(GIDRF, OIDRFDeactivate, t) }

type Route struct {
	Type  byte
	Value []byte
}

// AIDRoute routes the SELECT of aid, and what follows it, to route (an
// NFCEE ID or RouteDH) in the power states ps: type 0x02 with no
// qualifier bits, value route, power state, AID (NCI 2.0 §6.3.2). An
// entry for the element has no "block" qualifier (0x40): in a state ps
// leaves out the SELECT goes on as one without an entry, by the ISO-DEP
// entry: to the host, which refuses it and says why, as for a card of its
// own, or to an element's route, which nfcd keeps out of the states a
// payment card there may not answer in (Kario's model of the controller,
// not tried on one).
func AIDRoute(route byte, ps Powers, aid []byte) Route {
	return Route{Type: RouteAID, Value: append([]byte{route, byte(ps)}, aid...)}
}

func ProtoRoute(route byte, ps Powers, proto byte) Route {
	return Route{Type: RouteProto, Value: []byte{route, byte(ps), proto}}
}

func TechRoute(route byte, ps Powers, tech byte) Route {
	return Route{Type: RouteTech, Value: []byte{route, byte(ps), tech}}
}

// SystemCodeRoute routes a FeliCa reader polling for sc, its most
// significant octet first (as AOSP's NFA_EeAddSystemCodeRouting writes
// it).
func SystemCodeRoute(route byte, ps Powers, sc uint16) Route {
	return Route{Type: RouteSystemCode, Value: []byte{route, byte(ps), byte(sc >> 8), byte(sc)}}
}

// CoreSetPowerSubState: the phone is in state p (NCI 2.0 only).
func CoreSetPowerSubState(p PowerState) Packet {
	return cmd(GIDCore, OIDCorePowerSubState, byte(p))
}

// NFCEEDiscover lists the NFCEEs: NCI 1.0 asks to enable discovery (one
// octet), 2.0's command has no parameter (§10.2).
func NFCEEDiscover(v2 bool) Packet {
	if v2 {
		return cmd(GIDEE, OIDEEDiscover)
	}
	return cmd(GIDEE, OIDEEDiscover, 0x01)
}

// NFCEEModeSet enables the NFCEE id (§10.3).
func NFCEEModeSet(id byte) Packet { return cmd(GIDEE, OIDEEModeSet, id, EEModeEnable) }

// NFCEE is one NFCEE_DISCOVER_NTF: the NFCEE's ID, its status and the
// protocols it speaks; the information TLVs (and 2.0's power supply
// octet) after them are not read.
type NFCEE struct {
	ID, Status byte
	Protocols  []byte
}

func ParseNFCEE(pl []byte) (NFCEE, error) {
	if len(pl) < 3 || len(pl) < 3+int(pl[2]) {
		return NFCEE{}, errors.New("nci: short NFCEE_DISCOVER_NTF")
	}
	return NFCEE{ID: pl[0], Status: pl[1], Protocols: append([]byte(nil), pl[3:3+int(pl[2])]...)}, nil
}

// transaction reads what an applet told (EETriggerAppInit's data): its
// AID and its parameters, BER-TLVs whose length is one octet or 81 and
// one; ok false without an AID or with a TLV cut short.
func transaction(d []byte) (aid, data []byte, ok bool) {
	for len(d) > 0 {
		if len(d) < 2 {
			return nil, nil, false
		}
		tag, n, off := d[0], int(d[1]), 2
		if d[1] == 0x81 && len(d) >= 3 {
			n, off = int(d[2]), 3
		}
		if len(d) < off+n {
			return nil, nil, false
		}
		switch tag {
		case EETagAID:
			aid = append([]byte(nil), d[off:off+n]...)
		case EETagParameters:
			data = append([]byte(nil), d[off:off+n]...)
		}
		d = d[off+n:]
	}
	return aid, data, len(aid) > 0
}

// ListenRouting is the routing table in as many RF_SET_LISTEN_MODE_ROUTING
// commands as it takes, each saying whether more follow: at most max bytes
// of payload a command (MaxControlSize; 0, or more than the 255 a packet
// holds, is 255), but one entry at least.
func ListenRouting(rs []Route, max int) []Packet {
	if max <= 0 || max > 255 {
		max = 255
	}
	var out []Packet
	for len(rs) > 0 || len(out) == 0 {
		pl, n := []byte{0x00, 0x00}, 0
		for n < len(rs) && (n == 0 || len(pl)+2+len(rs[n].Value) <= max) {
			pl = append(append(pl, rs[n].Type, byte(len(rs[n].Value))), rs[n].Value...)
			n++
		}
		rs = rs[n:]
		if len(rs) > 0 {
			pl[0] = 0x01
		}
		pl[1] = byte(n)
		out = append(out, cmd(GIDRF, OIDRFListenRouting, pl...))
	}
	return out
}

// DataPackets splits data for connection conn into segments of at most max.
func DataPackets(conn byte, data []byte, max int) []Packet {
	var out []Packet
	for {
		n := min(len(data), max)
		out = append(out, Packet{MT: MTData, Conn: conn, PBF: n < len(data), Payload: append([]byte(nil), data[:n]...)})
		data = data[n:]
		if len(data) == 0 {
			return out
		}
	}
}

// Activation is RF_INTF_ACTIVATED_NTF: a reader activated the phone
// (listen modes, 0x80 and up) or the phone a card (poll modes; NFC-A
// gives the card's UID, SAK and ATQA).
type Activation struct {
	Interface, Protocol, Mode byte
	MaxData, Credits          int
	UID                       []byte
	SAK                       byte
	ATQA                      [2]byte
}

func ParseActivation(pl []byte) (Activation, error) {
	if len(pl) < 7 || len(pl) < 7+int(pl[6]) {
		return Activation{}, errors.New("nci: short RF_INTF_ACTIVATED_NTF")
	}
	a := Activation{Interface: pl[1], Protocol: pl[2], Mode: pl[3], MaxData: int(pl[4]), Credits: int(pl[5])}
	tech := pl[7 : 7+int(pl[6])]
	if a.Mode == PollA && len(tech) >= 3 {
		a.ATQA = [2]byte{tech[0], tech[1]}
		n := int(tech[2])
		if len(tech) >= 3+n {
			a.UID = append([]byte(nil), tech[3:3+n]...)
			if len(tech) >= 5+n && tech[3+n] >= 1 {
				a.SAK = tech[4+n]
			}
		}
	}
	return a, nil
}

// OpenNCI opens a raw NCI device (/dev/nxpnfc, /dev/pn544) and brings the
// controller up.
func OpenNCI(path string) (*NCI, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return NewNCI(f)
}

// NewNCI brings up the controller on rw: reset, init, field notifications.
func NewNCI(rw io.ReadWriteCloser) (*NCI, error) {
	n := &NCI{rw: rw, ev: make(chan Event, 256), rsp: make(chan Packet, 1), resetNt: make(chan Packet, 1),
		deactNt: make(chan Packet, 1), readAct: make(chan Activation, 1), credit: make(chan struct{}, 1),
		eeNt: make(chan Packet, 8), modeNt: make(chan Packet, 1)}
	go n.readLoop()
	if err := n.init(); err != nil {
		rw.Close()
		return nil, err
	}
	return n, nil
}

const nciTimeout = time.Second

func (n *NCI) init() error {
	rsp, err := n.command(CoreReset(true))
	if err != nil {
		return err
	}
	manufacturer := byte(0)
	if len(rsp.Payload) >= 3 {
		n.version = rsp.Payload[1]
	} else {
		select {
		case nt := <-n.resetNt:
			if len(nt.Payload) < 4 {
				return errors.New("nci: short CORE_RESET_NTF")
			}
			n.version, manufacturer = nt.Payload[2], nt.Payload[3]
		case <-time.After(nciTimeout):
			return errors.New("nci: no CORE_RESET_NTF")
		}
	}
	if rsp, err = n.command(CoreInit(n.version >= 0x20)); err != nil {
		return err
	}
	if n.version < 0x20 {
		manufacturer = InitManufacturer(rsp.Payload)
	}
	maxRouting := MaxRoutingSize(rsp.Payload, n.version >= 0x20)
	off, battery, sub := InitPowerStates(rsp.Payload, n.version >= 0x20)
	n.maxCtrl = MaxControlSize(rsp.Payload, n.version >= 0x20)
	if _, err := n.command(CoreSetConfig(Param{CfgRFFieldInfo, []byte{0x01}})); err != nil {
		return err
	}
	n.discoverEE(manufacturer)
	n.info = Info{Name: fmt.Sprintf("NCI %d.%d controller (manufacturer %02X)", n.version>>4, n.version&0x0F, manufacturer), SE: len(n.ees) > 0,
		MaxRouting: maxRouting, PowerOff: off, BatteryOff: battery, SubStates: sub}
	for i, ee := range n.ees {
		sep := ", "
		if i == 0 {
			sep = ", secure elements "
		}
		n.info.Name += fmt.Sprintf("%s%s (NFCEE %02X)", sep, ee.name, ee.id)
		n.info.Elements = append(n.info.Elements, ee.name)
	}
	return nil
}

// eeTimeout: how long the NFCEEs' notifications may take (the controller
// may power an element up first).
const eeTimeout = 2 * time.Second

// discoverEE lists the NFCEEs and enables those that speak APDUs, the
// secure elements Identity.SE is routed to, each named for the
// manufacturer's controller (eeNames); on 2.0 one is enabled only once
// NFCEE_MODE_SET_NTF says so (§10.3). A controller that refuses the
// discovery or lists none has no element, which is no error.
func (n *NCI) discoverEE(manufacturer byte) {
	rsp, err := n.command(NFCEEDiscover(n.version >= 0x20))
	if err != nil || len(rsp.Payload) < 2 {
		return
	}
	var found []NFCEE
	deadline := time.After(eeTimeout)
wait:
	for len(found) < int(rsp.Payload[1]) {
		select {
		case p := <-n.eeNt:
			if ee, err := ParseNFCEE(p.Payload); err == nil {
				found = append(found, ee)
			}
		case <-deadline:
			break wait
		}
	}
	for _, ee := range found {
		if ee.ID == RouteDH || ee.Status == EERemoved || !slices.Contains(ee.Protocols, EEProtoAPDU) {
			continue
		}
		if ee.Status == EEEnabled || n.enableEE(ee.ID) {
			n.ees = append(n.ees, namedEE{id: ee.ID, name: eeName(manufacturer, ee.ID, len(n.ees))})
		}
	}
}

// eeID is the NFCEE of the element name ("" the first), ok false without
// one.
func (n *NCI) eeID(name string) (byte, bool) {
	for _, ee := range n.ees {
		if name == "" || ee.name == name {
			return ee.id, true
		}
	}
	return 0, false
}

// eeOf is the name of the element whose NFCEE is id ("" for none).
func (n *NCI) eeOf(id byte) string {
	for _, ee := range n.ees {
		if ee.id == id {
			return ee.name
		}
	}
	return ""
}

func (n *NCI) enableEE(id byte) bool {
	select {
	case <-n.modeNt:
	default:
	}
	if _, err := n.command(NFCEEModeSet(id)); err != nil {
		return false
	}
	if n.version < 0x20 {
		return true
	}
	select {
	case p := <-n.modeNt:
		return len(p.Payload) >= 1 && p.Payload[0] == 0x00
	case <-time.After(eeTimeout):
		return false
	}
}

// command sends one command and waits for its response (NCI allows one
// in flight); a status other than OK is an error.
func (n *NCI) command(p Packet) (Packet, error) {
	n.cmdMu.Lock()
	defer n.cmdMu.Unlock()
	if _, err := n.rw.Write(p.Bytes()); err != nil {
		return Packet{}, err
	}
	select {
	case r := <-n.rsp:
		if r.GID != p.GID || r.OID != p.OID {
			return r, fmt.Errorf("nci: response %X/%X to command %X/%X", r.GID, r.OID, p.GID, p.OID)
		}
		if len(r.Payload) == 0 || r.Payload[0] != 0x00 {
			return r, fmt.Errorf("nci: command %X/%X: status %X", p.GID, p.OID, r.Payload)
		}
		return r, nil
	case <-time.After(nciTimeout):
		return Packet{}, fmt.Errorf("nci: no response to %X/%X", p.GID, p.OID)
	}
}

func (n *NCI) readLoop() {
	defer close(n.ev)
	for {
		p, err := ReadPacket(n.rw)
		if err != nil {
			return
		}
		switch p.MT {
		case MTRsp:
			select {
			case n.rsp <- p:
			default:
			}
		case MTNtf:
			n.notification(p)
		case MTData:
			n.data(p)
		}
	}
}

func (n *NCI) notification(p Packet) {
	switch {
	case p.GID == GIDCore && p.OID == OIDCoreReset:
		select {
		case n.resetNt <- p:
		default:
		}
	case p.GID == GIDCore && p.OID == OIDCoreConnCredits && len(p.Payload) >= 3:
		n.mu.Lock()
		for i := 0; i < int(p.Payload[0]) && 2+2*i < len(p.Payload); i++ {
			if p.Payload[1+2*i] == 0 {
				n.credits += int(p.Payload[2+2*i])
			}
		}
		n.mu.Unlock()
		select {
		case n.credit <- struct{}{}:
		default:
		}
	case p.GID == GIDRF && p.OID == OIDRFFieldInfo && len(p.Payload) >= 1:
		n.ev <- Event{Type: EventField, On: p.Payload[0] == 0x01}
	case p.GID == GIDRF && p.OID == OIDRFIntfActivated:
		a, err := ParseActivation(p.Payload)
		if err != nil {
			return
		}
		if a.Mode&0x80 == 0 {
			select {
			case n.readAct <- a:
			default:
			}
			return
		}
		n.mu.Lock()
		n.maxData, n.credits, n.partial, n.oversize = a.MaxData, a.Credits, nil, false
		n.mu.Unlock()
		n.ev <- Event{Type: EventActivated, ISODep: a.Interface == IntfISODep}
	case p.GID == GIDRF && p.OID == OIDRFDeactivate && len(p.Payload) >= 1:
		select {
		case n.deactNt <- p:
		default:
		}
		if p.Payload[0] == DeactSleep {
			n.ev <- Event{Type: EventDeactivated, Sleep: true}
		}
	case p.GID == GIDRF && p.OID == OIDRFEEAction && len(p.Payload) >= 3:
		// NFCEE ID, trigger, length and data: the AID, for a SELECT; the
		// protocol or the technology, for a route by it (ISO-DEP's and
		// NFC-A's are the routes a card asks for); the AID and parameters
		// TLVs, for an applet telling what it did.
		d := p.Payload[3:]
		if len(d) < int(p.Payload[2]) {
			return
		}
		d = d[:p.Payload[2]]
		switch p.Payload[1] {
		case EETriggerSelect:
			n.ev <- Event{Type: EventOffHost, AID: append([]byte(nil), d...), SE: n.eeOf(p.Payload[0])}
		case EETriggerProtocol:
			if len(d) == 1 && d[0] == ProtoISODep {
				n.ev <- Event{Type: EventOffHost, Match: MatchISODep, SE: n.eeOf(p.Payload[0])}
			}
		case EETriggerTech:
			if len(d) == 1 && d[0] == TechA {
				n.ev <- Event{Type: EventOffHost, Match: MatchNFCA, SE: n.eeOf(p.Payload[0])}
			}
		case EETriggerAppInit:
			if aid, data, ok := transaction(d); ok {
				n.ev <- Event{Type: EventTransaction, AID: aid, Data: data, SE: n.eeOf(p.Payload[0])}
			}
		}
	case p.GID == GIDEE && p.OID == OIDEEDiscover:
		select {
		case n.eeNt <- p:
		default:
		}
	case p.GID == GIDEE && p.OID == OIDEEModeSet:
		select {
		case n.modeNt <- p:
		default:
		}
	}
}

// MaxAPDU is the longest command a reader may send: an extended-length
// APDU (ISO/IEC 7816-4: header, Lc, 65535 bytes of data, Le).
const MaxAPDU = 4 + 3 + 65535 + 2

// data reassembles the reader's command on the static RF connection (0).
// A reader chaining more than MaxAPDU loses the whole command.
func (n *NCI) data(p Packet) {
	if p.Conn != 0 {
		return
	}
	n.mu.Lock()
	if !n.oversize {
		n.partial = append(n.partial, p.Payload...)
		n.oversize = len(n.partial) > MaxAPDU
	}
	whole, dropped := n.partial, n.oversize
	if n.oversize {
		n.partial = nil
	}
	if p.PBF {
		n.mu.Unlock()
		return
	}
	n.partial, n.oversize = nil, false
	n.mu.Unlock()
	if !dropped {
		n.ev <- Event{Type: EventAPDU, APDU: whole}
	}
}

func (n *NCI) Events() <-chan Event { return n.ev }
func (n *NCI) Info() Info           { return n.info }
func (n *NCI) Close() error         { return n.rw.Close() }

// Respond sends the answer in segments, each spending a credit.
func (n *NCI) Respond(apdu []byte) error {
	n.mu.Lock()
	max := n.maxData
	n.mu.Unlock()
	if max <= 0 {
		max = 255
	}
	for _, p := range DataPackets(0, apdu, max) {
		for {
			n.mu.Lock()
			ok := n.credits > 0
			if ok {
				n.credits--
			}
			n.mu.Unlock()
			if ok {
				break
			}
			select {
			case <-n.credit:
			case <-time.After(nciTimeout):
				return errors.New("nci: no credit to send on")
			}
		}
		if _, err := n.rw.Write(p.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

// stop ends discovery: the response, then the controller's notification.
func (n *NCI) stop() error {
	if !n.discovering {
		return nil
	}
	n.discovering = false
	select {
	case <-n.deactNt:
	default:
	}
	if _, err := n.command(RFDeactivate(DeactIdle)); err != nil {
		return err
	}
	select {
	case <-n.deactNt:
	case <-time.After(nciTimeout):
	}
	return nil
}

// Present programs the listen-mode identity and starts listening: a UID
// card answers as NFC-A with that NFCID1 (SAK 0x08; a controller may need
// vendor settings for it), HCE as ISO-DEP on NFC-A and NFC-B with ISO-DEP
// and the AIDs routed to the host, each element's AIDs and routes to its
// NFCEE (a FeliCa system code's on NFC-F too, 2.0 only). Routes to an
// element the controller did not enable are refused, never sent to the
// host instead; so is a routing table bigger than the controller said it
// holds, which it would refuse. nil, or a UID card, writes no table but
// takes away one with routes for the phone switched off.
func (n *NCI) Present(id *Identity) error {
	if id != nil {
		for _, a := range id.SE {
			if _, ok := n.eeID(a.SE); !ok {
				return ErrNoSE
			}
		}
		for _, r := range id.Routes {
			if _, ok := n.eeID(r.SE); !ok {
				return ErrNoSE
			}
		}
		if max := n.info.MaxRouting; max > 0 && RoutingSize(id) > max {
			return ErrRoutingFull
		}
	}
	n.opMu.Lock()
	defer n.opMu.Unlock()
	n.mu.Lock()
	n.id = clone(id)
	n.mu.Unlock()
	return n.listen(id)
}

func (n *NCI) listen(id *Identity) error {
	if err := n.stop(); err != nil {
		return err
	}
	if id == nil {
		return n.setRouting(nil, false)
	}
	modes := []byte{ListenA}
	isoDep := id.HCE || len(id.SE) > 0 || id.route(MatchISODep) != nil
	sak := byte(0x08)
	if isoDep {
		sak = 0x20
	}
	if _, err := n.command(CoreSetConfig(Param{CfgLANFCID1, id.UID}, Param{CfgLASelInfo, []byte{sak}})); err != nil {
		return err
	}
	// An identity with routes writes its table even when 1.0's state
	// leaves it empty: the one before must not go on routing.
	var rs []Route
	if isoDep || len(id.Routes) > 0 {
		rs = n.routes(id)
	}
	if err := n.setRouting(rs, isoDep || len(id.Routes) > 0); err != nil {
		return err
	}
	if isoDep {
		modes = append(modes, ListenB)
	}
	if n.version >= 0x20 && id.route(MatchFeliCa) != nil {
		modes = append(modes, ListenF)
	}
	if _, err := n.command(RFDiscover(modes...)); err != nil {
		return err
	}
	n.discovering = true
	return nil
}

// setRouting writes the routing table rs; with write false, an empty one
// only where the table before routes the phone switched off or its
// battery off, which the controller would go on applying once the phone
// is off, NFC switched off or not.
func (n *NCI) setRouting(rs []Route, write bool) error {
	if !write && !n.offRouted {
		return nil
	}
	for _, p := range ListenRouting(rs, n.maxCtrl) {
		if _, err := n.command(p); err != nil {
			return err
		}
	}
	n.offRouted = slices.ContainsFunc(rs, func(r Route) bool {
		return Powers(r.Value[1])&(PowerSwitchedOff|PowerBatteryOff) != 0
	})
	return nil
}

// routes is id's routing table for the controller and the phone's state
// now.
func (n *NCI) routes(id *Identity) []Route {
	n.mu.Lock()
	power := n.power
	n.mu.Unlock()
	return table(id, n.eeID, n.version >= 0x20, power, n.info.OffPowers())
}

// table is id's routing table in the order NCI 2.0 §6.3.2 asks for: the
// AIDs (the elements', each to its NFCEE as ee names them, then the
// host's), the system codes (2.0 only), the protocols, the technologies.
// ISO-DEP goes to the host unless a route sends it to an element: one
// entry for it, as AOSP's RoutingManager clears the host's. On 2.0 the
// elements' entries carry their own power states and the controller
// applies them in the state SetPowerState told it; 1.0 has "switched on"
// only, so the elements' entries are those of the state power, written
// again when it changes. An element's entry keeps the phone switched off
// and its battery off (both versions code them alike) where off has them,
// the ones the controller supports.
func table(id *Identity, ee func(string) (byte, bool), v2 bool, power PowerState, off Powers) []Route {
	dh := PowerSwitchedOn
	if v2 {
		dh = PowersAll
	}
	// to is an element's entry's route and power state; ok false where it
	// has none (no such element; on 1.0, a state ps leaves out, with no
	// off state either).
	to := func(se string, ps Powers) (byte, Powers, bool) {
		nfcee, ok := ee(se)
		switch {
		case !ok:
			return 0, 0, false
		case v2:
			return nfcee, ps & (PowersAll | off), true
		case ps.Has(power):
			return nfcee, PowerSwitchedOn | ps&off, true
		}
		return nfcee, ps & off, ps&off != 0
	}
	var aids, scs, protos, techs []Route
	for _, a := range id.SE {
		if nfcee, ps, ok := to(a.SE, a.Powers); ok {
			aids = append(aids, AIDRoute(nfcee, ps, a.AID))
		}
	}
	if id.HCE {
		for _, a := range id.AIDs {
			aids = append(aids, AIDRoute(RouteDH, dh, a))
		}
		if id.route(MatchISODep) == nil {
			protos = append(protos, ProtoRoute(RouteDH, dh, ProtoISODep))
		}
	}
	for _, r := range id.firstRoutes() {
		nfcee, ps, ok := to(r.SE, r.Powers)
		switch {
		case !ok:
		case r.Match == MatchFeliCa && v2:
			scs = append(scs, SystemCodeRoute(nfcee, ps, r.SystemCode))
		case r.Match == MatchISODep:
			protos = append(protos, ProtoRoute(nfcee, ps, ProtoISODep))
		case r.Match == MatchNFCA:
			techs = append(techs, TechRoute(nfcee, ps, TechA))
		}
	}
	return slices.Concat(aids, scs, protos, techs)
}

// RoutingSize is how many bytes of routing table id takes, as NCI counts
// them against Max Routing Table Size: every entry whole (its type,
// length, route, power state and value: an AID entry 4 and the AID, a
// technology or protocol entry 5, a system code entry 6), of the table
// 2.0 gets; 1.0's, the elements' entries of one power state (or an off
// state) and no system codes, is never bigger.
func RoutingSize(id *Identity) int {
	if id == nil {
		return 0
	}
	size := 0
	for _, r := range table(id, func(string) (byte, bool) { return 0, true }, true, ScreenOnUnlocked, 0) {
		size += 2 + len(r.Value)
	}
	return size
}

// SetPowerState tells an NCI 2.0 controller the phone's state
// (CORE_SET_POWER_SUB_STATE_CMD); a 1.0 one gets the routing table for
// the state instead. Without an element nothing is sent: the host's
// entries apply in every state.
func (n *NCI) SetPowerState(p PowerState) error {
	n.opMu.Lock()
	defer n.opMu.Unlock()
	n.mu.Lock()
	changed := n.power != p
	n.power = p
	id := clone(n.id)
	n.mu.Unlock()
	switch {
	case len(n.ees) == 0:
	case n.version >= 0x20:
		_, err := n.command(CoreSetPowerSubState(p))
		return err
	case changed && id != nil && len(id.SE)+len(id.Routes) > 0:
		return n.listen(id)
	}
	return nil
}

// Read polls NFC-A and NFC-B for a card, then listens as before.
func (n *NCI) Read(ctx context.Context) (Tag, error) {
	n.opMu.Lock()
	defer n.opMu.Unlock()
	if err := n.stop(); err != nil {
		return Tag{}, err
	}
	select {
	case <-n.readAct:
	default:
	}
	if _, err := n.command(RFDiscover(PollA, PollB)); err != nil {
		return Tag{}, err
	}
	n.discovering = true
	var t Tag
	err := ErrNoCard
	select {
	case a := <-n.readAct:
		t, err = Tag{UID: a.UID, ATQA: a.ATQA, SAK: a.SAK, ISODep: a.Protocol == ProtoISODep}, nil
	case <-ctx.Done():
	}
	n.mu.Lock()
	id := clone(n.id)
	n.mu.Unlock()
	if lerr := n.listen(id); lerr != nil && err == nil {
		err = lerr
	}
	return t, err
}
