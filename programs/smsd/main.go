// phone-smsd keeps the messages: received and sent SMS and multimedia
// messages (mms.go), their conversations (groups too), read and unread,
// the block list (a blocked sender's messages, and those holding a word of
// the list, go to a folder of their own, without a notification; the shell
// blocks calls by the same list), each conversation's draft, messages
// scheduled for later (schedule.go), outgoing messages' delivery,
// verification codes found in them, class 0
// messages until the shell showed them (flash.go), and the emergency
// alerts (cell broadcasts) received. telephonyd stays the radio side: it
// sends, receives and holds each received message until smsd has stored it
// and acknowledged it (link.go). Only the shell talks to it
// (32-messaging.md).
//
//	phone-smsd --run-dir DIR --state-dir DIR
package smsd

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/sdwatch"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
	"github.com/kario-os/kario/wire"
)

// maxParts: the longest message smsd sends, in SMS parts; maxImport: the
// most messages one import takes (the switch protocol's batch).
const (
	maxParts  = 10
	maxImport = 500
)

// Main is the program: kario-system runs it by the name it was called by.
func Main() {
	runDir := flag.String("run-dir", "/run/phone", "directory for service sockets")
	stateDir := flag.String("state-dir", "/var/lib/phone", "persistent state")
	flag.Parse()
	log.SetPrefix("phone-smsd: ")
	if err := os.MkdirAll(*runDir, 0o755); err != nil {
		log.Fatal(err)
	}
	st, err := openStore(filepath.Join(*stateDir, "smsd"))
	if err != nil {
		log.Fatal(err)
	}
	var hub atomic.Pointer[wire.Hub]
	s := newService(st, func(ev svc.SMSEvent) {
		if h := hub.Load(); h != nil {
			h.Broadcast(ev)
		}
	})
	sock := filepath.Join(*runDir, svc.SmsdSock)
	h, err := wire.ServeHub(sock, s.handle)
	if err != nil {
		log.Fatal(err)
	}
	hub.Store(h)
	log.Printf("%d messages, %d alerts on %s", len(st.msgs), len(st.alerts), sock)
	go s.sweep()
	go s.mmsLoop(nil)
	go s.schedLoop(nil)
	s.kickMMS()
	sdwatch.Watch(s.probe)
	s.tel.run(filepath.Join(*runDir, svc.TelephonydSock))
}

// probe passes where the requests and telephonyd's messages pass, for
// systemd's watchdog.
func (s *service) probe() {
	s.mu.Lock()
	s.mu.Unlock()
}

type service struct {
	mu   sync.Mutex
	st   *store
	emit func(svc.SMSEvent)
	tel  *telLink
	// flash: class 0 messages held for the shell (flash.go); simMMSC: the
	// selftest's MMSC (svc.SMSMMSSim), ownMMSC the simulated baseband's
	// otherwise (apn.go); mmsKick wakes the downloader, schedKick the
	// scheduled messages' sender (schedule.go); mmsPolls, schedPolls: the
	// times their timers woke them.
	flash      []*flashMsg
	simMMSC    string
	ownMMSC    string
	mmsKick    chan struct{}
	schedKick  chan struct{}
	mmsPolls   atomic.Int64
	schedPolls atomic.Int64
	// The MMS exchanges asking for the MMS access point's link, and
	// whether telephonyd brought one up for them (apn.go).
	linkMu    sync.Mutex
	linkUsers int
	linkHeld  bool
	// mmsWait: the downloads waiting for storage (mms.go); heldTold: the
	// received messages waiting for it the shell was last told of;
	// alertShown: the alerts shown though not stored, by channel and
	// serial number (broadcast).
	mmsWait    map[string]bool
	heldMu     sync.Mutex
	heldTold   atomic.Int32
	alertShown map[string]bool
}

func newService(st *store, emit func(svc.SMSEvent)) *service {
	s := &service{st: st, emit: emit, mmsKick: make(chan struct{}, 1), schedKick: make(chan struct{}, 1)}
	s.tel = &telLink{s: s, heldNow: make(chan struct{}, 1)}
	return s
}

// changed tells the shell that stored messages or the block list changed,
// with the store's version (s.mu held).
func (s *service) changed() {
	s.emit(svc.SMSEvent{Event: svc.SMSEventChanged, Version: s.st.seq})
}

// blocks is the block list with its version (s.mu held).
func (s *service) blocks() svc.SMSBlocks {
	return svc.SMSBlocks{BlockList: s.st.blockList(), Version: s.st.seq}
}

func (s *service) handle(method string, params json.RawMessage) (any, error) {
	switch method {
	case svc.SMSSend:
		var a svc.SMSSendReq
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return s.send(a)
	case svc.SMSState:
		s.mu.Lock()
		defer s.mu.Unlock()
		return svc.SMSStateRes{Pid: os.Getpid(), Messages: len(s.st.msgs), Alerts: len(s.st.alerts), Telephony: s.tel.up.Load(),
			MMSWait: s.st.waitingJobs(), Flash: len(s.flash)}, nil
	case svc.SMSFlashSave, svc.SMSDownload:
		var a ui.SMSIDArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if method == svc.SMSDownload {
			return map[string]bool{"ok": true}, s.redownload(a.ID)
		}
		return s.flashSave(a.ID)
	case svc.SMSPart:
		var a svc.SMSPartArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		return s.part(a)
	case svc.SMSMMSSim:
		var a struct{ MMSC string }
		_ = json.Unmarshal(params, &a)
		if s.tel.statusNow().Backend != "sim" {
			return nil, errors.New("only with the simulated baseband")
		}
		s.mu.Lock()
		s.simMMSC = a.MMSC
		s.mu.Unlock()
		return map[string]bool{"ok": true}, nil
	case svc.SMSScheduleSim:
		if s.tel.statusNow().Backend != "sim" {
			return nil, errors.New("only with the simulated baseband")
		}
		return map[string]int{"sent": s.sendScheduled()}, nil
	}
	var list ui.SMSListArgs
	var del ui.SMSDeleteArgs
	var blk ui.SMSBlockArgs
	for _, v := range []any{&list, &del, &blk} {
		_ = json.Unmarshal(params, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch method {
	case svc.SMSList:
		if list.Before != "" && s.st.byID[list.Before] == nil {
			return nil, errors.New("no such message")
		}
		return s.st.list(list), nil
	case svc.SMSThreads:
		return s.st.threads(list.Folder), nil
	case svc.SMSAlerts:
		return s.st.alertList(), nil
	case svc.SMSBlocked:
		return s.st.blockedList(), nil
	case svc.SMSScheduled:
		return map[string]int{"scheduled": s.st.countScheduled()}, nil
	case svc.SMSUnnotified:
		msgs, alerts := s.st.unnotified()
		return svc.SMSUnnotifiedRes{Messages: msgs, Alerts: alerts, Flash: s.flashWaiting(), Held: int(s.heldTold.Load())}, nil
	case svc.SMSNotified:
		var a struct{ IDs []string }
		_ = json.Unmarshal(params, &a)
		keys, rest := s.flashShown(a.IDs)
		s.tel.ack(keys...)
		return map[string]bool{"ok": true}, s.st.notified(rest)
	case svc.SMSPartMedia:
		var a svc.SMSPartArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := s.st.setPartMedia(a.ID, a.Index, a.Media); err != nil {
			return nil, err
		}
		s.changed()
		return map[string]bool{"ok": true}, nil
	case svc.SMSRegion:
		var a struct{ Region string }
		_ = json.Unmarshal(params, &a)
		return map[string]string{"region": s.st.reg()}, s.st.setRegion(a.Region)
	case svc.SMSKnown:
		var a struct{ Numbers []string }
		_ = json.Unmarshal(params, &a)
		s.st.known = map[string]bool{}
		for _, n := range a.Numbers {
			if k := s.st.key(n); k != "" {
				s.st.known[k] = true
			}
		}
		return map[string]int{"known": len(s.st.known)}, nil
	case svc.SMSOnly:
		var a struct {
			On      bool
			Numbers []string
		}
		_ = json.Unmarshal(params, &a)
		return map[string]bool{"on": a.On}, s.st.setOnly(a.On, a.Numbers)
	case svc.SMSBlockList:
		return s.blocks(), nil
	case svc.SMSBlockSet:
		var a ui.BlockSetArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := s.st.setBlock(a); err != nil {
			return nil, err
		}
		s.changed()
		return s.blocks(), nil
	case svc.SMSImport:
		var a svc.SMSImportArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if len(a.Messages) > maxImport {
			return nil, fmt.Errorf("at most %d messages an import", maxImport)
		}
		ids, err := s.st.importMessages(a.Messages)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(ids, func(id string) bool { return id != "" }) {
			s.changed()
		}
		return svc.SMSImportRes{IDs: ids}, nil
	case svc.SMSDeleteImported:
		n, err := s.st.removeImported(del.IDs)
		if n > 0 {
			s.changed()
		}
		return map[string]int{"deleted": n}, err
	case svc.SMSDraft:
		var a ui.SMSDraftArgs
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		if err := s.st.setDraft(a.Peer, a.Text); err != nil {
			return nil, err
		}
		s.changed()
		return map[string]bool{"ok": true}, nil
	case svc.SMSRead:
		n, err := s.st.markRead(list.Peer)
		if n > 0 {
			s.changed()
		}
		return map[string]int{"read": n}, err
	case svc.SMSDelete:
		gone, err := s.st.remove(del.IDs, del.Peer)
		if len(gone) > 0 {
			s.changed()
		}
		return svc.SMSDeleteRes{Deleted: len(gone), IDs: gone}, err
	case svc.SMSBlock:
		if err := s.st.block(blk.Number, blk.On); err != nil {
			return nil, err
		}
		s.changed()
		return s.st.blockedList(), nil
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

// send stores the message as sending, then hands it to telephonyd, whose
// events settle it, or for a multimedia one (pictures, a subject, several
// recipients) to the MMSC; an id sends a failed or a scheduled one now. A
// due time keeps it scheduled until then (schedule.go).
func (s *service) send(req svc.SMSSendReq) (ui.SMS, error) {
	if m, ok, err := s.sentFor(req.Req); ok {
		return m, err
	}
	to, text, id := req.To, req.Text, req.ID
	if id == "" && req.At != 0 {
		if err := s.checkDue(req.At, req.Zone); err != nil {
			return ui.SMS{}, err
		}
	}
	if id == "" {
		if peers := splitPeers(to); len(peers) > 1 || len(req.Parts) > 0 || strings.TrimSpace(req.Subject) != "" {
			if err := checkRecipients(peers); err != nil {
				return ui.SMS{}, err
			}
			return s.sendMMS(peers, req)
		}
	}
	s.mu.Lock()
	var m *ui.SMS
	var err error
	if id != "" {
		old := s.st.byID[id]
		switch {
		case old == nil || old.Dir != "out":
			err = errors.New("no such message")
		case old.State != ui.SMSFailed && old.State != ui.SMSScheduled:
			err = errors.New("only a message that was not sent can be sent again")
		default:
			m, err = s.st.setState(id, ui.SMSSending, true, req.Req)
		}
	} else if err = checkMessage(to, text); err == nil {
		m, err = s.st.addOutgoing(strings.TrimSpace(to), text, req.At, req.Zone, req.Req)
	}
	if err != nil {
		s.mu.Unlock()
		return ui.SMS{}, err
	}
	out := *m
	s.mu.Unlock()
	s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out})
	if out.State == ui.SMSScheduled {
		s.kickSchedule()
		return out, nil
	}
	return s.handOn(out, id != "")
}

// sentFor answers a request smsd took before, in this process or the one
// before a restart (ok): the message stored for it, a text handed on again
// while still sending. The old process may have died before telephonyd
// had it or after (telephonyd takes an id once). A multimedia one is not
// posted again: the MMSC would send it twice, and one never posted fails
// (stale) and can be sent again.
func (s *service) sentFor(req string) (m ui.SMS, ok bool, err error) {
	if req == "" {
		return ui.SMS{}, false, nil
	}
	s.mu.Lock()
	id := s.st.byReq(req)
	stored := s.st.byID[id]
	if stored != nil {
		m = *stored
	}
	s.mu.Unlock()
	switch {
	case id == "":
		return ui.SMS{}, false, nil
	case stored == nil:
		return ui.SMS{}, true, errors.New("no such message")
	case m.State != ui.SMSSending || m.Kind == ui.SMSKindMMS:
		return m, true, nil
	}
	m, err = s.handOn(m, false)
	return m, true, err
}

// telSendWait: telephonyd answers sms.send at once (the network's answer
// comes later as an event); a telephonyd that does not answer within it
// is hung, and the message fails as on any send error, well before the
// Shell gives up on smsd's sms.send (two minutes, shell/broker.go).
var telSendWait = 20 * time.Second

// handOn hands a message stored as sending to telephonyd, or a multimedia
// one to the MMSC. again: the user sends it again (or a scheduled one is
// due), which telephonyd sends even under an id it took: smsd may have
// failed it as stale.
func (s *service) handOn(out ui.SMS, again bool) (ui.SMS, error) {
	if out.Kind == ui.SMSKindMMS {
		go s.postMMS(out.ID)
		return out, nil
	}
	params := map[string]any{"to": out.Peer, "text": out.Text, "id": out.ID}
	if again {
		params["again"] = true
	}
	if err := s.tel.callTimeout(svc.TelSMSSend, params, nil, telSendWait); err != nil {
		_ = s.settle(out.ID, ui.SMSFailed)
		out.State = ui.SMSFailed
		return out, err
	}
	return out, nil
}

func checkRecipients(peers []string) error {
	if len(peers) == 0 {
		return errors.New("enter a number")
	}
	if len(peers) > ui.MaxGroup {
		return fmt.Errorf("at most %d recipients", ui.MaxGroup)
	}
	for _, p := range peers {
		if utf8.RuneCountInString(p) > 20 {
			return fmt.Errorf("%q is not a number", p)
		}
	}
	return nil
}

func checkMessage(to, text string) error {
	to = strings.TrimSpace(to)
	if to == "" || utf8.RuneCountInString(to) > 20 {
		return errors.New("enter a number")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("empty message")
	}
	if parts, _, _ := ui.SMSSegments(text); parts > maxParts {
		return fmt.Errorf("the message is too long (at most %d parts)", maxParts)
	}
	return nil
}

// settle records an outgoing message's state and tells the shell.
func (s *service) settle(id, state string) error {
	s.mu.Lock()
	m, err := s.st.setState(id, state, false, "")
	var out ui.SMS
	if m != nil {
		out = *m
	}
	s.mu.Unlock()
	if m != nil {
		s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out})
	}
	return err
}

// sweep fails messages left sending by a telephonyd that went away.
func (s *service) sweep() {
	for {
		s.mu.Lock()
		ids := s.st.stale(s.st.now().Add(-3 * time.Minute).Unix())
		s.mu.Unlock()
		for _, id := range ids {
			log.Printf("%s: no outcome from telephonyd; not sent", id)
			if err := s.settle(id, ui.SMSFailed); err != nil {
				log.Print(err)
			}
		}
		time.Sleep(time.Minute)
	}
}
