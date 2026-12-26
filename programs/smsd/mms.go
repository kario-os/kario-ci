package smsd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/kario-os/kario/mms"
	"github.com/kario-os/kario/statefile"
	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// Multimedia messages (OMA MMS 1.3 over WAP push and HTTP, 32-messaging.md
// §11). A notification arrives in an 8-bit SMS: smsd stores it as a
// message waiting to be downloaded, acknowledges the SMS, then fetches the
// m-retrieve.conf from the content location over the MMS access point
// (apn.go), keeps its parts (the shell moves pictures into the media
// library), tells the MMSC it has it (m-notifyresp.ind) and notifies. A
// download that fails is tried again three times, then left for the user
// (sms.download). Sending writes an m-send.req (pictures made to fit,
// AMR-NB voice notes as they are), keeps it until the MMSC answers
// m-send.conf, and matches the delivery report (m-delivery.ind, a WAP
// push again) by the MMSC's message ID.

// Limits: the largest 8-bit SMS user data read (a WAP push of several
// parts), a message fetched, a message sent (what operators take), its
// text.
const (
	maxDataSMS   = 4 << 10
	maxMMSBytes  = 2 << 20
	maxSendBytes = 300 << 10
	maxMMSText   = 5000
	maxPartName  = 64
)

// mmsRetry: the waits before the second, third and fourth try.
var mmsRetry = []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

// receivedData takes an 8-bit message: a WAP push for the MMS user agent,
// or a service indication; anything else is not for the user (no app
// listens on data ports) and goes. A message dropped is logged by its id,
// never by its sender's number (telephonyd journals no numbers either).
func (s *service) receivedData(m ui.SMS, raw []byte) error {
	push, err := mms.ParsePush(raw)
	if err != nil {
		log.Printf("%s: data message not a WAP push (%v): dropped", m.ID, err)
		return nil
	}
	switch {
	case push.IsMMS():
		p, err := mms.Decode(push.Body)
		if err != nil {
			log.Printf("%s: unreadable MMS PDU (%v): dropped", m.ID, err)
			return nil
		}
		switch p.Type {
		case mms.NotificationInd:
			return s.mmsNotified(m, p)
		case mms.DeliveryInd:
			return s.mmsDelivered(p)
		}
		log.Printf("%s: MMS PDU %d not handled", m.ID, p.Type)
		return nil
	case strings.EqualFold(push.ContentType, mms.TypeSIC):
		si, err := mms.ParseSI(push.Body)
		if err != nil {
			log.Printf("%s: unreadable service indication (%v): dropped", m.ID, err)
			return nil
		}
		m.Text = validText(strings.TrimSpace(si.Text + "\n" + si.Href))
		return s.received(m)
	}
	log.Printf("%s: WAP push of %q: dropped", m.ID, push.ContentType)
	return nil
}

// mmsNotified stores a notification as a message to download. The SMS
// comes from the operator's MMS gateway; the message is the sender's.
func (s *service) mmsNotified(sms ui.SMS, p *mms.PDU) error {
	if p.ContentLocation == "" {
		log.Printf("%s: MMS notification without a location: dropped", sms.ID)
		return nil
	}
	at := sms.At
	if at == 0 {
		at = s.st.now().Unix()
	}
	m := ui.SMS{ID: sms.ID, Peer: validText(firstOf(p.From, sms.Peer)), Subject: limitText(p.Subject, 200), At: at}
	job := mmsJob{Location: validText(p.ContentLocation), TxID: validText(p.TransactionID), Expiry: p.Expiry, Size: p.Size}
	if p.ExpiryAfter > 0 {
		job.Expiry = at + p.ExpiryAfter
	}
	s.mu.Lock()
	stored, err := s.st.receiveMMS(m, job)
	var out ui.SMS
	if stored != nil {
		out = *stored
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if stored != nil {
		s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out})
		s.kickMMS()
	}
	return nil
}

// mmsDelivered records a delivery report of a message smsd sent.
func (s *service) mmsDelivered(p *mms.PDU) error {
	s.mu.Lock()
	id := s.st.bySentID(p.MessageID)
	s.mu.Unlock()
	if id == "" {
		return nil
	}
	switch p.Status {
	case mms.StatusRetrieved, 134:
		return s.settle(id, ui.SMSDelivered)
	case mms.StatusExpired, mms.StatusRejected, mms.StatusUnrecognised, mms.StatusUnreachable:
		return s.settle(id, ui.SMSFailed)
	}
	return nil
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

// validText: a string from a PDU as the store keeps it (its log is JSON,
// which has no bytes that are not UTF-8): what smsd holds is what it reads
// back after a restart, the transaction ID it answers the MMSC with too.
func validText(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

func limitText(s string, n int) string {
	s = validText(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func (s *service) kickMMS() {
	select {
	case s.mmsKick <- struct{}{}:
	default:
	}
}

// mmsPoll: how often mmsLoop looks again while a download waits.
var mmsPoll = 30 * time.Second

// mmsLoop downloads what is due when kicked, and every mmsPoll while a
// download waits (a try due later, the storage full). With none waiting it
// has no timer: a notification, the user's download and the start kick
// it. mmsPolls counts the timer's turns; stop (tests) ends it.
func (s *service) mmsLoop(stop <-chan struct{}) {
	for {
		var poll <-chan time.Time
		s.mu.Lock()
		if s.st.jobsToTry() > 0 {
			poll = time.After(mmsPoll)
		}
		s.mu.Unlock()
		select {
		case <-stop:
			return
		case <-s.mmsKick:
		case <-poll:
			s.mmsPolls.Add(1)
		}
		s.mmsRun()
	}
}

func (s *service) mmsRun() {
	s.mu.Lock()
	jobs := s.st.dueJobs(s.st.now().Unix())
	s.mu.Unlock()
	for _, j := range jobs {
		s.download(j)
	}
}

func (s *service) message(id string) (ui.SMS, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.st.byID[id]
	if m == nil {
		return ui.SMS{}, false
	}
	return *m, true
}

// download fetches one message and stores what it holds. Without room for
// the largest message it is not fetched; what does not fit once fetched
// (the storage full) leaves no part behind, and the MMSC is not told smsd
// has it: both are downloaded again once space is freed (mmsWait).
func (s *service) download(j mmsJob) {
	m, ok := s.message(j.ID)
	if !ok {
		return
	}
	if j.Expiry != 0 && s.st.now().Unix() > j.Expiry {
		s.mmsWaitFor(j.ID, false)
		m.MMS = ui.MMSExpired
		_ = s.mmsStore(m, nil, false)
		return
	}
	if free, err := storageFree(s.st.dir); err == nil && free < maxMMSBytes+mmsSpare {
		if s.mmsWaitFor(j.ID, true) {
			log.Printf("%s: not downloaded: %d KB free; tried again once there is space", j.ID, free>>10)
		}
		return
	}
	apn, err := s.mmsAPN()
	var conf *mms.PDU
	if err == nil {
		conf, err = s.fetch(apn, j.Location)
	}
	if err != nil {
		j.Tries++
		log.Printf("%s: download %d failed: %v", j.ID, j.Tries, err)
		if j.Tries > len(mmsRetry) {
			m.MMS = ui.MMSFailed
			j.Next, j.Force = 0, false
			_ = s.mmsStore(m, &j, true)
			return
		}
		j.Next = s.st.now().Add(mmsRetry[j.Tries-1]).Unix()
		s.mu.Lock()
		err := s.st.commit(change{Op: "job", Job: &j})
		s.mu.Unlock()
		if err != nil {
			log.Print(err)
		}
		return
	}
	u, files := s.content(m, conf)
	s.mu.Lock()
	if u.Folder == "" && s.st.blockedFor(u) != "" {
		u.Folder = ui.SMSFolderBlocked
	}
	s.mu.Unlock()
	err = s.keepParts(m.ID, files)
	if err == nil {
		err = s.mmsStore(u, nil, true)
	}
	if err != nil {
		s.dropParts(m.ID, files)
		s.mu.Lock()
		if sj := s.st.jobs[j.ID]; sj != nil {
			sj.Next = s.st.now().Add(mmsRetry[len(mmsRetry)-1]).Unix()
		}
		s.mu.Unlock()
		if s.mmsWaitFor(j.ID, true) {
			log.Printf("%s: downloaded, not stored (%v); downloaded again later", j.ID, err)
		}
		return
	}
	s.mmsWaitFor(j.ID, false)
	go s.notifyResp(apn, j.TxID)
}

// partWrite writes a part's file (tests make it fail as a full disk does).
var partWrite = statefile.Write

// keepParts writes a downloaded message's parts; after an error none is
// left.
func (s *service) keepParts(id string, files [][]byte) error {
	for i, data := range files {
		if data == nil {
			continue
		}
		if err := partWrite(s.st.partPath(id, i), data, 0o600); err != nil {
			s.dropParts(id, files[:i])
			return fmt.Errorf("part %d: %w", i, err)
		}
	}
	return nil
}

func (s *service) dropParts(id string, files [][]byte) {
	for i, data := range files {
		if data != nil {
			_ = os.Remove(s.st.partPath(id, i))
		}
	}
}

// mmsSpare: the free space a download leaves, beyond the largest message.
const mmsSpare = 1 << 20

var storageFree = statfsFree

// statfsFree is the bytes free (to unprivileged users) on dir's file
// system.
func statfsFree(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// mmsWaitFor records whether a download waits for storage, and tells the
// shell when the count changed; true when it did not wait before.
func (s *service) mmsWaitFor(id string, wait bool) bool {
	s.mu.Lock()
	was := s.mmsWait[id]
	if wait {
		if s.mmsWait == nil {
			s.mmsWait = map[string]bool{}
		}
		s.mmsWait[id] = true
	} else {
		delete(s.mmsWait, id)
	}
	s.mu.Unlock()
	if was != wait {
		s.tellHeld()
	}
	return wait && !was
}

// tellHeld tells the shell how many received messages wait for storage
// (link.go, mmsWait) when that changed.
func (s *service) tellHeld() {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	s.mu.Lock()
	n := s.tel.heldIn()
	for id := range s.mmsWait {
		if m := s.st.byID[id]; m != nil && (m.MMS == ui.MMSPending || m.MMS == ui.MMSDownloading) {
			n++
		}
	}
	s.mu.Unlock()
	if s.heldTold.Swap(int32(n)) != int32(n) {
		s.emit(svc.SMSEvent{Event: svc.SMSEventHeld, Held: n})
	}
}

// mmsStore records a received message's new state and tells the shell.
func (s *service) mmsStore(u ui.SMS, j *mmsJob, notify bool) error {
	s.mu.Lock()
	m, err := s.st.mmsUpdate(u, j, notify)
	var out ui.SMS
	if m != nil {
		out = *m
	}
	s.mu.Unlock()
	if err != nil {
		log.Printf("%s: %v", u.ID, err)
		return err
	}
	s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out, New: notify && out.Folder == ""})
	return nil
}

func (s *service) fetch(a svc.MMSAPN, loc string) (*mms.PDU, error) {
	if err := fetchable(loc, a); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, loc, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", mms.TypeMMS+", */*")
	req.Header.Set("User-Agent", userAgent)
	via, release, err := s.mmsLink()
	if err != nil {
		return nil, err
	}
	defer release()
	resp, err := mmsClient(a, via).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the MMSC answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMMSBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMMSBytes {
		return nil, errors.New("the message is too large")
	}
	p, err := mms.Decode(raw)
	if err != nil {
		return nil, err
	}
	if p.Type != mms.RetrieveConf || (p.RetrieveStatus != 0 && p.RetrieveStatus != mms.RetrieveOK) {
		return nil, fmt.Errorf("the MMSC gave message type %d, status %d %s", p.Type, p.RetrieveStatus, p.RetrieveText)
	}
	return p, nil
}

const userAgent = "Kario-MMS/1.0"

// content is what a retrieved message holds: its text parts together, the
// other parts (files: their bytes, by index), the sender and, in a group,
// everyone else but this phone.
func (s *service) content(m ui.SMS, p *mms.PDU) (ui.SMS, [][]byte) {
	m.MMS = ""
	m.Peer = firstOf(p.From, m.Peer)
	m.Subject = limitText(firstOf(p.Subject, m.Subject), 200)
	if p.Date > 0 {
		m.At = p.Date
	}
	var texts []string
	var files [][]byte
	m.Parts = nil
	for _, part := range mms.Order(p) {
		ct := strings.ToLower(part.ContentType)
		if ct == mms.TypeText {
			texts = append(texts, part.Text())
			continue
		}
		name := limitText(strings.Map(func(r rune) rune {
			if r < 0x20 || r == '/' || r == '\\' {
				return '_'
			}
			return r
		}, firstOf(part.Name, part.Location, part.ContentID)), maxPartName)
		m.Parts = append(m.Parts, ui.SMSPart{Type: ct, Name: name, Size: int64(len(part.Data)), Local: true})
		files = append(files, part.Data)
	}
	m.Text = limitText(strings.TrimSpace(strings.Join(texts, "\n")), maxMMSText)
	m.Code = findCode(m.Text)
	m.Members = s.members(m.Peer, append(append([]string(nil), p.To...), p.Cc...))
	return m, files
}

// members are a group's numbers besides this phone's: the sender and the
// other recipients; nil for a message to this phone alone. Without this
// phone's number, a single recipient is this phone.
func (s *service) members(from string, to []string) []string {
	own := s.tel.statusNow().Own
	s.mu.Lock()
	defer s.mu.Unlock()
	ownKey := s.st.key(own)
	if own == "" && len(to) == 1 {
		return nil
	}
	seen := map[string]bool{s.st.key(from): true}
	out := []string{from}
	for _, t := range to {
		k := s.st.key(t)
		if k == "" || seen[k] || (own != "" && k == ownKey) {
			continue
		}
		seen[k] = true
		out = append(out, t)
		if len(out) == ui.MaxGroup {
			break
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// notifyResp tells the MMSC the message arrived (m-notifyresp.ind).
func (s *service) notifyResp(a svc.MMSAPN, txid string) {
	raw, err := mms.Encode(&mms.PDU{Type: mms.NotifyRespInd, TransactionID: txid, Status: mms.StatusRetrieved})
	if err == nil {
		_, err = s.post(a, raw)
	}
	if err != nil {
		log.Printf("telling the MMSC about %s: %v", txid, err)
	}
}

func (s *service) post(a svc.MMSAPN, raw []byte) (*mms.PDU, error) {
	req, err := http.NewRequest(http.MethodPost, a.MMSC, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mms.TypeMMS)
	req.Header.Set("Accept", mms.TypeMMS+", */*")
	req.Header.Set("User-Agent", userAgent)
	via, release, err := s.mmsLink()
	if err != nil {
		return nil, err
	}
	defer release()
	resp, err := mmsClient(a, via).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("the MMSC answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil || len(body) == 0 {
		return nil, err
	}
	return mms.Decode(body)
}

// redownload is sms.download: a failed (or blocked) message tried again.
func (s *service) redownload(id string) error {
	s.mu.Lock()
	m := s.st.byID[id]
	j := s.st.jobs[id]
	if m == nil || j == nil || m.Dir != "in" || (m.MMS != ui.MMSFailed && m.MMS != ui.MMSPending) {
		s.mu.Unlock()
		return errors.New("nothing to download")
	}
	job := *j
	job.Tries, job.Next, job.Force = 0, 0, true
	u := *m
	u.MMS = ui.MMSPending
	_, err := s.st.mmsUpdate(u, &job, false)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.kickMMS()
	return nil
}

// sendMMS stores a multimedia message going out and hands it to the MMSC.
func (s *service) sendMMS(to []string, req svc.SMSSendReq) (ui.SMS, error) {
	if len(req.Parts) > ui.MaxMMSMedia {
		return ui.SMS{}, fmt.Errorf("at most %d pictures a message", ui.MaxMMSMedia)
	}
	if utf8.RuneCountInString(req.Text) > maxMMSText {
		return ui.SMS{}, errors.New("the message is too long")
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Parts) == 0 {
		return ui.SMS{}, errors.New("empty message")
	}
	room := maxSendBytes - len(req.Text) - len(req.Subject) - 2<<10
	var atts []mms.Attachment
	var parts []ui.SMSPart
	for _, p := range req.Parts {
		data, mt, name, err := sendPart(p, room/max(1, len(req.Parts)), len(atts)+1)
		if err != nil {
			return ui.SMS{}, err
		}
		atts = append(atts, mms.Attachment{ContentType: mt, Name: name, Data: data})
		parts = append(parts, ui.SMSPart{Type: mt, Name: name, Size: int64(len(data)), Media: p.Media})
	}
	s.mu.Lock()
	m, err := s.st.addOutgoingMMS(to, req.Text, limitText(req.Subject, 200), parts, req.At, req.Zone, req.Req, func(id string) ([]byte, error) {
		raw, err := mms.Encode(mms.NewSendReq(id, to, req.Subject, req.Text, atts))
		if err == nil && len(raw) > maxSendBytes {
			err = errors.New("the message is too large")
		}
		return raw, err
	})
	var out ui.SMS
	if m != nil {
		out = *m
	}
	s.mu.Unlock()
	if err != nil {
		return ui.SMS{}, err
	}
	s.emit(svc.SMSEvent{Event: svc.SMSEventMessage, SMS: &out})
	if out.State == ui.SMSScheduled {
		s.kickSchedule()
		return out, nil
	}
	go s.postMMS(out.ID)
	return out, nil
}

// sendPart is the nth part of a message going out, in room bytes: a
// picture made to fit (mms.FitImage), or a voice note as it is, which
// goes only as AMR-NB (audio/amr: package audio/amr records it).
func sendPart(p svc.SMSPartIn, room, n int) (data []byte, mediaType, name string, err error) {
	if !strings.HasPrefix(strings.ToLower(p.Type), "audio/") && !bytes.HasPrefix(p.Data, []byte(mms.AMRMagic)) {
		data, mediaType, err = mms.FitImage(p.Data, room)
		return data, mediaType, fmt.Sprintf("image%d%s", n, map[string]string{mms.TypeJPEG: ".jpg", mms.TypePNG: ".png", mms.TypeGIF: ".gif"}[mediaType]), err
	}
	if _, ok := mms.AMRLength(p.Data); !ok {
		return nil, "", "", errors.New("a voice note goes as AMR-NB (audio/amr)")
	}
	if len(p.Data) > room {
		return nil, "", "", errors.New("the voice note is too long for a message")
	}
	return p.Data, mms.TypeAMR, fmt.Sprintf("voice%d.amr", n), nil
}

// postMMS hands a stored outgoing message to the MMSC.
func (s *service) postMMS(id string) {
	raw, err := os.ReadFile(s.st.outboxPath(id))
	var a svc.MMSAPN
	if err == nil {
		a, err = s.mmsAPN()
	}
	var conf *mms.PDU
	if err == nil {
		conf, err = s.post(a, raw)
	}
	if err == nil && (conf == nil || conf.Type != mms.SendConf || conf.ResponseStatus != mms.ResponseOK) {
		err = errors.New("the MMSC refused it")
		if conf != nil {
			err = fmt.Errorf("the MMSC refused it (%d %s)", conf.ResponseStatus, conf.ResponseText)
		}
	}
	if err != nil {
		log.Printf("%s: not sent: %v", id, err)
		if serr := s.settle(id, ui.SMSFailed); serr != nil {
			log.Print(serr)
		}
		return
	}
	s.mu.Lock()
	err = s.st.recordSent(conf.MessageID, id)
	s.mu.Unlock()
	if err != nil {
		log.Print(err)
	}
	if err := s.settle(id, ui.SMSSent); err != nil {
		log.Print(err)
	}
	_ = os.Remove(s.st.outboxPath(id))
}

// part is SMSPart: the bytes of a part smsd keeps.
func (s *service) part(a svc.SMSPartArgs) (svc.SMSPartRes, error) {
	s.mu.Lock()
	m := s.st.byID[a.ID]
	var p ui.SMSPart
	ok := m != nil && a.Index >= 0 && a.Index < len(m.Parts) && m.Parts[a.Index].Local
	if ok {
		p = m.Parts[a.Index]
	}
	s.mu.Unlock()
	if !ok {
		return svc.SMSPartRes{}, errors.New("no such part")
	}
	raw, err := os.ReadFile(s.st.partPath(a.ID, a.Index))
	if err != nil {
		return svc.SMSPartRes{}, err
	}
	return svc.SMSPartRes{Type: p.Type, Name: p.Name, Data: raw}, nil
}
