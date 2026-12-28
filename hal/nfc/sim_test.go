package nfc

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// host plays the phone's side against a Sim: it presents id once it has
// seen a polling loop and answers commands with card. offHost are the
// AIDs it was told an element answered, as "element aid"; told the
// transactions elements told.
type host struct {
	mu      sync.Mutex
	s       *Sim
	id      *Identity
	card    func(apdu []byte) []byte
	frames  []PollingFrame
	actives int
	halted  bool
	offHost []string
	told    []Event
	stop    chan struct{}
}

func runHost(s *Sim, id *Identity, card func([]byte) []byte) *host {
	h := &host{s: s, id: id, card: card, stop: make(chan struct{})}
	go func() {
		for {
			select {
			case e := <-s.Events():
				h.mu.Lock()
				switch e.Type {
				case EventFrame:
					h.frames = append(h.frames, e.Frame)
					if e.Frame.Type == FrameOff {
						_ = s.Present(h.id)
					}
				case EventActivated:
					h.actives++
				case EventDeactivated:
					h.halted = h.halted || e.Sleep
				case EventOffHost:
					h.offHost = append(h.offHost, e.SE+" "+hex.EncodeToString(e.AID)+routeNames[e.Match])
				case EventTransaction:
					h.told = append(h.told, e)
				case EventAPDU:
					if h.card == nil {
						break
					}
					if r := h.card(e.APDU); r != nil {
						_ = s.Respond(r)
					}
				}
				h.mu.Unlock()
			case <-h.stop:
				return
			}
		}
	}()
	return h
}

func (h *host) done() { close(h.stop) }

func (h *host) seen() (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.actives, h.halted
}

func TestDoorReader(t *testing.T) {
	home, office := []byte{0x04, 0xA1, 0xB2, 0xC3}, []byte{0x04, 0xD5, 0xE6, 0xF7}
	door := DoorReader{Name: "office", Accept: [][]byte{office}}
	s := NewSim()
	h := runHost(s, &Identity{UID: home}, nil)
	r := s.Tap(door, time.Second)
	if r.OK || r.ISODep {
		t.Fatalf("the office door opened for the home card: %+v", r)
	}
	time.Sleep(20 * time.Millisecond)
	if actives, halted := h.seen(); actives != 2 || halted {
		t.Fatalf("a refused card is polled again, not halted: %d activations, halted %v", actives, halted)
	}
	h.mu.Lock()
	hint := ReaderHint(h.frames[2])
	h.mu.Unlock()
	if hint != HintAccess {
		t.Fatalf("the door says it is %d, frames %+v", hint, h.frames)
	}
	h.done()
	s = NewSim()
	h = runHost(s, &Identity{UID: office}, nil)
	if r := s.Tap(door, time.Second); !r.OK || !bytes.Equal(r.UID, office) {
		t.Fatalf("the office card: %+v", r)
	}
	time.Sleep(20 * time.Millisecond)
	if actives, halted := h.seen(); actives != 1 || !halted {
		t.Fatalf("an accepted card is halted: %d activations, halted %v", actives, halted)
	}
	h.done()
	s = NewSim()
	h = runHost(s, &Identity{HCE: true}, func([]byte) []byte { return SWNotFound })
	if r := s.Tap(door, time.Second); r.OK || r.UID[0] != 0x08 {
		t.Fatalf("HCE answers with a random UID the door does not know: %+v", r)
	}
	h.done()
}

func TestTransitGate(t *testing.T) {
	aid, _ := hex.DecodeString("F04651545241")
	balance := 300
	card := func(apdu []byte) []byte {
		switch {
		case SelectAID(apdu) != nil && bytes.Equal(SelectAID(apdu), aid):
			return SWOK
		case SelectAID(apdu) != nil:
			return SWNotFound
		case bytes.Equal(apdu, GetBalance):
			return append(binary.BigEndian.AppendUint32(nil, uint32(balance)), SWOK...)
		case len(apdu) == 14 && apdu[1] == 0x54:
			fare := int(binary.BigEndian.Uint32(apdu[5:9]))
			if fare > balance {
				return SWInsufficient
			}
			balance -= fare
			return append(binary.BigEndian.AppendUint32(nil, uint32(balance)), SWOK...)
		}
		return SWUnknown
	}
	s := NewSim()
	h := runHost(s, &Identity{HCE: true, AIDs: [][]byte{aid}}, card)
	defer h.done()
	gate := TransitGate{Name: "gate", AID: aid, Fare: 200}
	if r := s.Tap(gate, time.Second); !r.OK || r.Note != "balance 100" {
		t.Fatalf("first trip: %+v", r)
	}
	if r := s.Tap(gate, time.Second); r.OK || r.Note != "insufficient balance" {
		t.Fatalf("second trip with ¥1 left: %+v", r)
	}
	other := TransitGate{Name: "elsewhere", AID: []byte{0xF0, 9, 9, 9, 9}, Fare: 200}
	if r := s.Tap(other, time.Second); r.OK {
		t.Fatalf("another city's gate took the card: %+v", r)
	}
}

func TestPaymentTerminal(t *testing.T) {
	aid, _ := hex.DecodeString("F0465150415901")
	ppse, _ := hex.DecodeString(ppseHex)
	fci := []byte{0x6F, 0x00, 0x84, byte(len(ppse))}
	fci = append(fci, ppse...)
	entry := append([]byte{0x61, byte(2 + len(aid)), 0x4F, byte(len(aid))}, aid...)
	fci = append(fci, 0xA5, byte(3+len(entry)), 0xBF, 0x0C, byte(len(entry)))
	fci = append(fci, entry...)
	fci[1] = byte(len(fci) - 2)
	card := func(apdu []byte) []byte {
		switch sel := SelectAID(apdu); {
		case bytes.Equal(sel, ppse):
			return append(append([]byte(nil), fci...), SWOK...)
		case bytes.Equal(sel, aid):
			return SWOK
		case sel != nil:
			return SWNotFound
		case apdu[1] == 0x70:
			return append(bytes.Repeat([]byte{0x5A}, 8), SWOK...)
		}
		return SWUnknown
	}
	s := NewSim()
	h := runHost(s, &Identity{HCE: true, AIDs: [][]byte{ppse, aid}}, card)
	defer h.done()
	if r := s.Tap(PaymentTerminal{Name: "till", AID: aid, Amount: 1500}, time.Second); !r.OK {
		t.Fatalf("payment: %+v", r)
	}
	if r := s.Tap(PaymentTerminal{Name: "till", AID: []byte{0xA0, 0, 0, 3, 0x33}, Amount: 1500}, time.Second); r.OK || r.Note != "card not supported" {
		t.Fatalf("a terminal for another scheme: %+v", r)
	}
}

// A reader that selects no AID (the selftest's nfc-a and iso-dep readers)
// opens for a door card's UID without a command; else its NFC-A frame, or
// its ISO-DEP command, reaches the element a route sends it to and it
// opens for the answer it wants. Without that route the frame gets no
// answer and the command reaches the host. Its loop names no kind of
// reader.
func TestNativeReader(t *testing.T) {
	home := []byte{0x04, 0xA1, 0xB2, 0xC3}
	el := &offHost{card: func(cmd []byte) []byte {
		switch {
		case bytes.Equal(cmd, readBlock):
			return block
		case bytes.Equal(cmd, getVersion):
			return version
		}
		return SWConditions
	}}
	mifare := NativeReader{Cmd: readBlock, Want: block, Accept: [][]byte{home}}
	desfire := NativeReader{ISO: true, Cmd: getVersion, Want: version}
	nfcA, isoDep := OffHostRoute{Match: MatchNFCA, Powers: PowersAll, SE: ESE1}, OffHostRoute{Match: MatchISODep, Powers: PowersAll, SE: ESE1}
	for _, c := range []struct {
		name string
		id   *Identity
		r    NativeReader
		ok   bool
		// the commands the element heard; the host was told a route sent
		// the reader there
		cmds int
		told []string
	}{
		{"the door card's UID", &Identity{UID: home, HCE: true, Routes: []OffHostRoute{isoDep}}, mifare, true, 0, nil},
		{"NFC-A's route", &Identity{HCE: true, Routes: []OffHostRoute{nfcA}}, mifare, true, 1, []string{"eSE1 nfc-a"}},
		{"no NFC-A route", &Identity{HCE: true, Routes: []OffHostRoute{isoDep}}, mifare, false, 0, nil},
		{"ISO-DEP's route", &Identity{HCE: true, Routes: []OffHostRoute{isoDep}}, desfire, true, 1, []string{"eSE1 iso-dep"}},
		{"ISO-DEP the host's", &Identity{HCE: true, Routes: []OffHostRoute{nfcA}}, desfire, false, 0, nil},
		{"a UID card", &Identity{UID: home}, desfire, false, 0, nil},
	} {
		s := NewSim()
		s.SetSE(el)
		h := runHost(s, c.id, func([]byte) []byte { return SWUnknown })
		before, _ := el.seen()
		r := s.Tap(c.r, 300*time.Millisecond)
		told := h.caughtUp(t)
		after, _ := el.seen()
		_, halted := h.seen()
		h.done()
		if r.OK != c.ok || halted != c.ok || after-before != c.cmds || !slices.Equal(told, c.told) {
			t.Errorf("%s: %+v, halted %v; the element heard %d commands (want %d), the host was told %v (want %v)",
				c.name, r, halted, after-before, c.cmds, told, c.told)
		}
	}
	for _, f := range mifare.Loop() {
		if ReaderHint(f) != 0 {
			t.Fatalf("the loop names a kind of reader: %+v", mifare.Loop())
		}
	}
}

// A FeliCa reader (the selftest's felica) finds a card by the system code
// entries alone: the element its system code's route sends it to answers
// its poll and gets its Read Without Encryption, framed with the length
// and that element's IDm. Another system code, its route in a state it
// leaves out, NFC-A's and ISO-DEP's routes, a UID card and HCE answer
// nothing. The host hears of no activation, only of the route; the loop
// polls NFC-F alone and names no kind of reader.
func TestFeliCaReader(t *testing.T) {
	rwe := []byte{0x06, 0x01, 0x0B, 0x00, 0x01, 0x80, 0x00}
	var heard [][]byte
	el := &offHost{card: func(cmd []byte) []byte {
		heard = append(heard, cmd)
		return SWConditions
	}}
	campus := FeliCaReader{SystemCode: 0x4B41, Cmd: rwe, Want: SWConditions}
	sc := func(code uint16, ps Powers) OffHostRoute {
		return OffHostRoute{Match: MatchFeliCa, SystemCode: code, Powers: ps, SE: ESE1}
	}
	nfcA, isoDep := OffHostRoute{Match: MatchNFCA, Powers: PowersAll, SE: ESE1}, OffHostRoute{Match: MatchISODep, Powers: PowersAll, SE: ESE1}
	// what the element hears of a reader that reached it: LEN, the
	// command code, the IDm, the rest
	frame := append(append([]byte{16, 0x06}, (&simElement{name: ESE1}).idm()...), rwe[1:]...)
	for _, c := range []struct {
		name string
		id   *Identity
		ok   bool
		// the host was told a route sent the reader to the element
		told []string
	}{
		{"its system code's route", &Identity{HCE: true, Routes: []OffHostRoute{nfcA, isoDep, sc(0x0003, PowersAll), sc(0x4B41, PowersAll)}}, true, []string{"eSE1 felica"}},
		{"another system code", &Identity{HCE: true, Routes: []OffHostRoute{sc(0x0003, PowersAll)}}, false, nil},
		{"its route in a state it leaves out", &Identity{Routes: []OffHostRoute{sc(0x4B41, PowersOf(ScreenOffLocked))}}, false, nil},
		{"no NFC-F route", &Identity{HCE: true, Routes: []OffHostRoute{nfcA, isoDep}}, false, nil},
		{"a UID card", &Identity{UID: []byte{0x04, 0xA1, 0xB2, 0xC3}}, false, nil},
		{"HCE", &Identity{HCE: true}, false, nil},
	} {
		heard = nil
		s := NewSim()
		s.SetSE(el)
		h := runHost(s, c.id, func([]byte) []byte { return SWUnknown })
		r := s.Tap(campus, 300*time.Millisecond)
		told := h.caughtUp(t)
		actives, halted := h.seen()
		h.done()
		var want [][]byte
		if c.ok {
			want = [][]byte{frame}
		}
		if r.OK != c.ok || actives != 0 || halted || !slices.EqualFunc(heard, want, bytes.Equal) || !slices.Equal(told, c.told) {
			t.Errorf("%s: %+v, %d activations, halted %v; the element heard % X (want % X), the host was told %v (want %v)",
				c.name, r, actives, halted, heard, want, told, c.told)
		}
	}
	loop := campus.Loop()
	if !slices.ContainsFunc(loop, func(f PollingFrame) bool { return f.Type == FrameF }) ||
		slices.ContainsFunc(loop, func(f PollingFrame) bool { return f.Type == FrameA || ReaderHint(f) != 0 }) {
		t.Fatalf("the loop: %+v", loop)
	}
}

// A script's till (the selftest's script reader) sends each command once
// the card answered the one before and keeps every answer; it stops at the
// first answer its step does not want, the commands after it never reach
// the card, and halts only a card that answered every step as wanted. Its
// loop names no kind of reader.
func TestScriptReader(t *testing.T) {
	aid, _ := hex.DecodeString("F04651545241")
	var heard [][]byte
	card := func(apdu []byte) []byte {
		heard = append(heard, apdu)
		switch sel := SelectAID(apdu); {
		case bytes.Equal(sel, aid):
			return SWOK
		case sel != nil:
			return SWNotFound
		case bytes.Equal(apdu, GetBalance):
			return append(binary.BigEndian.AppendUint32(nil, 500), SWOK...)
		}
		return SWUnknown
	}
	sel, other := Select(aid), Select([]byte{0xF0, 9, 9, 9, 9})
	for _, c := range []struct {
		name    string
		steps   []ScriptStep
		ok      bool
		answers []string
	}{
		{"every answer wanted", []ScriptStep{{sel, "9000"}, {GetBalance, "000001F49000"}}, true, []string{"9000", "000001F49000"}},
		{"no wants", []ScriptStep{{sel, ""}, {GetBalance, ""}}, true, []string{"9000", "000001F49000"}},
		{"a pattern", []ScriptStep{{sel, "9000"}, {GetBalance, "......f4*"}}, true, []string{"9000", "000001F49000"}},
		{"the SELECT refused", []ScriptStep{{other, "9000"}, {GetBalance, "9000"}}, false, []string{"6A82"}},
		{"a balance not wanted", []ScriptStep{{sel, "9000"}, {GetBalance, "000003E89000"}, {sel, "9000"}}, false, []string{"9000", "000001F49000"}},
		{"a status word not wanted", []ScriptStep{{sel, "9000"}, {[]byte{0x80, 0xCA, 0x00, 0x00, 0x00}, "9000"}, {GetBalance, ""}}, false, []string{"9000", "6F00"}},
	} {
		s := NewSim()
		h := runHost(s, &Identity{HCE: true, AIDs: [][]byte{aid}}, card)
		h.mu.Lock()
		heard = nil
		h.mu.Unlock()
		r := &ScriptReader{Steps: c.steps}
		res := s.Tap(r, 300*time.Millisecond)
		h.caughtUp(t)
		_, halted := h.seen()
		h.mu.Lock()
		cmds := len(heard)
		h.mu.Unlock()
		h.done()
		var answers []string
		for _, a := range r.Answers {
			answers = append(answers, strings.ToUpper(hex.EncodeToString(a)))
		}
		if res.OK != c.ok || halted != c.ok || !slices.Equal(answers, c.answers) || cmds != len(c.answers) {
			t.Errorf("%s: %+v, halted %v, answers %v (want %v), the card got %d commands", c.name, res, halted, answers, c.answers, cmds)
		}
	}
	for _, f := range (&ScriptReader{}).Loop() {
		if ReaderHint(f) != 0 {
			t.Fatalf("the loop names a kind of reader: %+v", f)
		}
	}
}

// What a script's step may want: a status word whatever comes before it,
// the whole answer, a pattern of it; anything but hex digits, . and * is
// refused.
func TestWanted(t *testing.T) {
	balance := []byte{0x00, 0x00, 0x01, 0xF4, 0x90, 0x00}
	for _, c := range []struct {
		want string
		ok   bool
	}{
		{"", true}, {"9000", true}, {"6A82", false}, {"000001F49000", true}, {"000001f49000", true},
		{"000001F4", false}, {"01F49000", false}, {"*9000", true}, {"........9000", true}, {"......9000", false},
		{"0000*", true}, {"*", true}, {"*6A82", false}, {"90..", false},
	} {
		if err := CheckWant(c.want); err != nil {
			t.Fatalf("%q: %v", c.want, err)
		}
		if got := Wanted(c.want, balance); got != c.ok {
			t.Errorf("%q of %X: %v, want %v", c.want, balance, got, c.ok)
		}
	}
	if Wanted("9000", []byte{0x90}) {
		t.Error("a one-byte answer has no status word")
	}
	for _, bad := range []string{"90 00", "9000?", "[9]000", "0x9000", `\9000`, "9000/"} {
		if CheckWant(bad) == nil {
			t.Errorf("%q taken", bad)
		}
	}
}

func TestSilentHost(t *testing.T) {
	s := NewSim()
	h := runHost(s, nil, nil)
	defer h.done()
	if r := s.Tap(DoorReader{Name: "d"}, time.Second); r.OK || r.Loops != simLoops {
		t.Fatalf("a phone that presents nothing: %+v", r)
	}
	h.mu.Lock()
	h.id = &Identity{HCE: true}
	h.mu.Unlock()
	start := time.Now()
	if r := s.Tap(TransitGate{Name: "g", AID: []byte{1, 2, 3, 4, 5}, Fare: 1}, 100*time.Millisecond); r.OK || r.Note == "" {
		t.Fatalf("an app that never answers: %+v", r)
	}
	if time.Since(start) > time.Second {
		t.Fatal("the reader waited past its patience")
	}
}

// An identity set before the field is answered at once, as a controller
// answers on its own while the host sleeps; a fixed UID with ISO-DEP (a
// dual-interface card) opens a UID door and pays a transit gate.
func TestAnswersOnItsOwn(t *testing.T) {
	home, aid := []byte{0x04, 0xA1, 0xB2, 0xC3}, []byte{0xF0, 0x46, 0x51, 0x54, 0x52}
	s := NewSim()
	go func() {
		for e := range s.Events() {
			if e.Type == EventAPDU {
				_ = s.Respond(append(binary.BigEndian.AppendUint32(nil, 500), SWOK...))
			}
		}
	}()
	_ = s.Present(&Identity{UID: home, HCE: true, AIDs: [][]byte{aid}})
	r := s.Tap(DoorReader{Name: "home", Accept: [][]byte{home}}, time.Second)
	if !r.OK || r.Loops != 1 || !bytes.Equal(r.UID, home) || !r.ISODep {
		t.Fatalf("the door, the identity set before the field: %+v", r)
	}
	if r := s.Tap(TransitGate{Name: "gate", AID: aid, Fare: 200}, time.Second); !r.OK || r.Loops != 1 {
		t.Fatalf("the gate, the same identity: %+v", r)
	}
}

func within(t *testing.T, d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	t.Cleanup(cancel)
	return ctx
}

func TestRead(t *testing.T) {
	s := NewSim()
	if _, err := s.Read(within(t, 30*time.Millisecond)); err != ErrNoCard {
		t.Fatalf("nothing held: %v", err)
	}
	s.Hold(&Tag{UID: []byte{1, 2, 3, 4}, SAK: 0x08, Encrypted: true})
	tag, err := s.Read(within(t, time.Second))
	if err != nil || !tag.Encrypted || tag.SAK != 0x08 {
		t.Fatalf("read %+v %v", tag, err)
	}
	if _, err := s.Exchange(GetBalance); err != ErrNotISODep {
		t.Fatalf("a UID card took a command: %v", err)
	}
}

// A read stops as soon as it is cancelled, not when its time is up.
func TestReadCancelled(t *testing.T) {
	s := NewSim()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	time.AfterFunc(50*time.Millisecond, cancel)
	t0 := time.Now()
	if _, err := s.Read(ctx); err != ErrNoCard || time.Since(t0) > 2*time.Second {
		t.Fatalf("cancelled read: %v after %v", err, time.Since(t0))
	}
}

// A smart card read in reader mode answers commands until it is taken
// away or released.
func TestExchange(t *testing.T) {
	s := NewSim()
	aid := []byte{0xF0, 0x46, 0x51, 0x54, 0x52, 0x4E, 0x53}
	if _, err := s.Exchange(GetBalance); err != ErrLost {
		t.Fatalf("nothing read: %v", err)
	}
	s.HoldApplet(&Tag{UID: []byte{4, 1, 2, 3}, SAK: 0x20, ISODep: true}, TransitApplet{AID: aid, Balance: 1234})
	if _, err := s.Read(within(t, time.Second)); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Exchange(Select(aid)); err != nil || SW(r) != 0x9000 {
		t.Fatalf("select: %X %v", r, err)
	}
	if r, err := s.Exchange(Select([]byte{1, 2, 3, 4, 5})); err != nil || SW(r) != 0x6A82 {
		t.Fatalf("select of another AID: %X %v", r, err)
	}
	r, err := s.Exchange(GetBalance)
	if err != nil || len(r) != 6 || binary.BigEndian.Uint32(r) != 1234 {
		t.Fatalf("balance: %X %v", r, err)
	}
	s.Release()
	if _, err := s.Exchange(GetBalance); err != ErrLost {
		t.Fatalf("released: %v", err)
	}
	if _, err := s.Read(within(t, time.Second)); err != nil {
		t.Fatal(err)
	}
	s.HoldApplet(&Tag{UID: []byte{4, 1, 2, 3}, SAK: 0x20, ISODep: true}, TransitApplet{AID: aid})
	if _, err := s.Exchange(GetBalance); err != ErrLost {
		t.Fatalf("another card put on the phone answered for the one read: %v", err)
	}
}

func TestTLVFind(t *testing.T) {
	data, _ := hex.DecodeString("6F1A840E325041592E5359532E4444463031A508BF0C056103" + "4F01AA")
	if got := TLVFind(data, 0x4F); len(got) != 1 || got[0][0] != 0xAA {
		t.Fatalf("4F in %X: %X", data, got)
	}
	if SelectAID(Select([]byte{1, 2, 3, 4, 5})) == nil || SelectAID([]byte{0x80, 0xA4, 0x04, 0, 1, 1}) != nil {
		t.Fatal("SelectAID")
	}
}
