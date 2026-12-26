// Package tsm is a stand-in for a card issuer's trusted service manager
// (TSM): a server that installs and personalises an applet in a secure
// element (hal/se) over SCP03, through a wallet app on the phone that only
// relays APDUs between the server and the element. The app sees the
// commands' headers and their encrypted data, never a key or the
// personalisation, and the element refuses any byte it changes. The
// server writes the access rules that let the app reach what it installed
// in the element's ARA-M, as the issuer does (SEAC v1.1 §5), and takes
// them out with it.
//
// A real TSM keeps the issuer security domain's keys in an HSM and talks
// to its own wallet app over its own protocol (GlobalPlatform Amendment
// B's remote management over HTTP is the standard one); this one holds
// TEST KEYS (hal/se's, and supplementary domain keys it draws per job)
// and speaks a JSON protocol of its own: the app POSTs a Request, the
// server answers the commands for one applet, the app POSTs their
// answers back, until the server says done or gives an error.
package tsm

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/kario-os/kario/hal/se"
)

// Service is what an install job puts in the element: a supplementary
// security domain for the service provider, a load file with an applet
// kind, an applet installed from it, and its personalisation.
type Service struct {
	SSD, LoadFile, Module, Applet []byte
	Kind                          string
	Data                          []byte
}

// Transit is the demo service: hal/se's purse with 5.00 on it, under
// proprietary AIDs (ISO 7816-5 category F).
var Transit = Service{
	SSD:      []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F, 0x53, 0x44},
	LoadFile: []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F, 0x50, 0x4B},
	Module:   []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F, 0x50, 0x4D},
	Applet:   []byte{0xF0, 0x4B, 0x41, 0x52, 0x49, 0x4F, 0x54, 0x50},
	Kind:     se.PurseKind,
	Data:     se.PurseData(500),
}

// Jobs: install the service, or take it out again (its domain with
// everything in it).
const (
	JobInstall = "install"
	JobRemove  = "remove"
)

// Level is the security level the server asks for: every command MACed
// and its data encrypted, every answer MACed and its data encrypted.
const Level = se.LevelCMAC | se.LevelCDEC | se.LevelRMAC | se.LevelRENC

// Request is the app's: Job starts one, Session and Answers (hex, in the
// order of the commands) continue it.
type Request struct {
	Job     string   `json:"job,omitempty"`
	Session string   `json:"session,omitempty"`
	Answers []string `json:"answers,omitempty"`
}

// Reply is the server's: the next commands (hex) for the applet AID, or
// Done, or Error (the job is over).
type Reply struct {
	Session  string   `json:"session,omitempty"`
	AID      string   `json:"aid,omitempty"`
	Commands []string `json:"commands,omitempty"`
	Done     bool     `json:"done,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// Server is the TSM. ISD is the element issuer's key set. App is the
// service provider's app as the element's rules name it (a Hash-REF-DO:
// on Kario the SHA-256 of its developer key, the identity the system
// gives an app for the element's rules): the rules a job writes let that
// app, and no other, reach the security domain and the applet.
type Server struct {
	ISD     se.Keys
	App     []byte
	Service Service
	// Rand gives the host challenges and the supplementary domain's keys
	// (crypto/rand when nil).
	Rand io.Reader

	mu   sync.Mutex
	seq  int
	jobs map[string]*job
}

type job struct {
	kind  string
	step  int
	host  *se.Host
	ssd   se.Keys
	names []string
}

func (s *Server) random(n int) ([]byte, error) {
	r := s.Rand
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST a request", http.StatusMethodNotAllowed)
		return
	}
	var req Request
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "not a request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.Next(req))
}

// Next is one exchange of a job.
func (s *Server) Next(req Request) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[string]*job{}
	}
	id := req.Session
	j := s.jobs[id]
	switch {
	case id == "" && (req.Job == JobInstall || req.Job == JobRemove):
		s.seq++
		id = fmt.Sprintf("j%d", s.seq)
		j = &job{kind: req.Job}
		s.jobs[id] = j
	case id == "":
		return Reply{Error: fmt.Sprintf("no job %q", req.Job)}
	case j == nil:
		return Reply{Session: id, Error: "no such session"}
	}
	var answers [][]byte
	for _, a := range req.Answers {
		b, err := hex.DecodeString(a)
		if err != nil {
			delete(s.jobs, id)
			return Reply{Session: id, Error: "an answer is not hex"}
		}
		answers = append(answers, b)
	}
	rep, err := s.step(j, answers)
	if err != nil || rep.Done {
		delete(s.jobs, id)
	}
	if err != nil {
		return Reply{Session: id, Error: err.Error()}
	}
	rep.Session = id
	return rep
}

func lv(fields ...[]byte) []byte {
	var out []byte
	for _, f := range fields {
		out = append(append(out, byte(len(f))), f...)
	}
	return out
}

func command(ins, p1, p2 byte, data []byte) []byte {
	return append(append([]byte{0x80, ins, p1, p2, byte(len(data))}, data...), 0x00)
}

// open starts a session with the domain aid under keys: its INITIALIZE
// UPDATE.
func (s *Server) open(j *job, keys se.Keys, aid []byte) (Reply, error) {
	challenge, err := s.random(8)
	if err != nil {
		return Reply{}, err
	}
	h, cmd, err := se.NewHost(keys, challenge)
	if err != nil {
		return Reply{}, err
	}
	j.host, j.names = h, []string{"INITIALIZE UPDATE"}
	return Reply{AID: hex.EncodeToString(aid), Commands: []string{hex.EncodeToString(cmd)}}, nil
}

// batch authenticates the session opened by the answer to INITIALIZE
// UPDATE and wraps the commands after its EXTERNAL AUTHENTICATE. The
// stand-in's keys are not diversified, so its key diversification data
// are zeros; a TSM that derives each card's keys from them fails the
// cryptogram on any other.
func (j *job) batch(aid []byte, init []byte, names []string, cmds ...[]byte) (Reply, error) {
	if len(init) < 10 || !bytes.Equal(init[:10], make([]byte, 10)) {
		return Reply{}, fmt.Errorf("the security domain %X: not the key diversification data of the stand-in", aid)
	}
	ext, err := j.host.Authenticate(init, aid, Level)
	if err != nil {
		return Reply{}, fmt.Errorf("the security domain %X did not authenticate: %w", aid, err)
	}
	out := []string{hex.EncodeToString(ext)}
	for _, c := range cmds {
		w, err := j.host.Wrap(c)
		if err != nil {
			return Reply{}, err
		}
		out = append(out, hex.EncodeToString(w))
	}
	j.names = append([]string{"EXTERNAL AUTHENTICATE"}, names...)
	return Reply{AID: hex.EncodeToString(aid), Commands: out}, nil
}

// check reads the answers to a batch: EXTERNAL AUTHENTICATE's in clear,
// the others' R-MAC checked and data decrypted; each must be '9000'.
func (j *job) check(answers [][]byte) error {
	if len(answers) != len(j.names) {
		return fmt.Errorf("%d answers to %d commands", len(answers), len(j.names))
	}
	for i, a := range answers {
		r := a
		if i > 0 {
			var err error
			if r, err = j.host.Unwrap(a); err != nil {
				return fmt.Errorf("the answer to %s: %w", j.names[i], err)
			}
		}
		if len(r) < 2 || r[len(r)-2] != 0x90 || r[len(r)-1] != 0 {
			return fmt.Errorf("the element refused %s: %X", j.names[i], r[max(len(r)-2, 0):])
		}
	}
	return nil
}

// rule is the rule letting the app reach aid with every APDU.
func (s *Server) rule(aid []byte) se.SEACRule {
	return se.SEACRule{AID: aid, Hash: s.App, APDU: se.AccessAlways}
}

// rulesCommands are INSTALL [for personalization] of the ARA-M and a
// STORE DATA of each of the ARA-M's commands, the last marked so (SEAC
// v1.1 §5), and their names.
func rulesCommands(names []string, cmds [][]byte, rules ...[]byte) ([]string, [][]byte) {
	names = append(names, "INSTALL [for personalization] of the ARA-M")
	cmds = append(cmds, command(0xE6, 0x20, 0x00, lv(nil, nil, se.ARAM, nil, nil, nil)))
	for i, r := range rules {
		p1 := byte(0x10)
		if i == len(rules)-1 {
			p1 = 0x90
		}
		names = append(names, fmt.Sprintf("STORE DATA of the ARA-M's command %d", i))
		cmds = append(cmds, command(0xE2, p1, byte(i), r))
	}
	return names, cmds
}

// step checks the answers to the last commands and gives the next. An
// install is the ISD's session (the domain's rule, the domain, its
// keys), the domain's (the applet), then the ISD's again (the applet's
// rule); a remove the ISD's (the domain with everything in it, and both
// rules). The domain's rule goes first (the ARA-M takes a rule for an
// applet it does not hold, and the same rule again on the next try): an
// element gone part-way keeps no domain that its app cannot reach to
// have it removed.
func (s *Server) step(j *job, answers [][]byte) (Reply, error) {
	sv := s.Service
	j.step++
	switch j.step {
	case 1:
		if len(s.App) != 20 && len(s.App) != 32 {
			return Reply{}, errors.New("the TSM has no app to write the element's rules for")
		}
		return s.open(j, s.ISD, se.ISDAID)
	case 2:
		if len(answers) != 1 {
			return Reply{}, errors.New("no answer to INITIALIZE UPDATE")
		}
		if j.kind == JobRemove {
			names, cmds := rulesCommands([]string{"DELETE of the security domain"},
				[][]byte{command(0xE4, 0x00, 0x80, append([]byte{0x4F, byte(len(sv.SSD))}, sv.SSD...))},
				se.DeleteRule(sv.Applet, s.App), se.DeleteRule(sv.SSD, s.App))
			return j.batch(se.ISDAID, answers[0], names, cmds...)
		}
		var err error
		if j.ssd, err = s.drawKeys(); err != nil {
			return Reply{}, err
		}
		names, cmds := rulesCommands(nil, nil, se.StoreRule(s.rule(sv.SSD)))
		names = append(names, "INSTALL of the security domain", "INSTALL [for personalization] of the security domain", "STORE DATA of its keys")
		cmds = append(cmds, command(0xE6, 0x0C, 0x00, lv(se.SDPackageAID, se.SDModuleAID, sv.SSD, []byte{se.PrivSecurityDomain, se.PrivAuthorizedManage, 0},
			[]byte{0xC9, 0x00}, nil)),
			command(0xE6, 0x20, 0x00, lv(nil, nil, sv.SSD, nil, nil, nil)),
			command(0xE2, 0x80, 0x00, se.KeySetData(j.ssd, s.ISD.DEK)))
		return j.batch(se.ISDAID, answers[0], names, cmds...)
	case 3:
		if err := j.check(answers); err != nil {
			return Reply{}, err
		}
		if j.kind == JobRemove {
			return Reply{Done: true}, nil
		}
		return s.open(j, j.ssd, sv.SSD)
	case 4:
		if len(answers) != 1 {
			return Reply{}, errors.New("no answer to INITIALIZE UPDATE")
		}
		file := se.LoadFileData(sv.Kind)
		half := len(file) / 2
		return j.batch(sv.SSD, answers[0],
			[]string{"INSTALL [for load]", "LOAD block 0", "LOAD block 1", "INSTALL of the applet", "INSTALL [for personalization] of the applet",
				"STORE DATA of the applet"},
			command(0xE6, 0x02, 0x00, lv(sv.LoadFile, nil, nil, nil, nil)),
			command(0xE8, 0x00, 0x00, file[:half]),
			command(0xE8, 0x80, 0x01, file[half:]),
			command(0xE6, 0x0C, 0x00, lv(sv.LoadFile, sv.Module, sv.Applet, []byte{0x00}, []byte{0xC9, 0x00}, nil)),
			command(0xE6, 0x20, 0x00, lv(nil, nil, sv.Applet, nil, nil, nil)),
			command(0xE2, 0x80, 0x00, sv.Data))
	case 5:
		if err := j.check(answers); err != nil {
			return Reply{}, err
		}
		return s.open(j, s.ISD, se.ISDAID)
	case 6:
		if len(answers) != 1 {
			return Reply{}, errors.New("no answer to INITIALIZE UPDATE")
		}
		names, cmds := rulesCommands(nil, nil, se.StoreRule(s.rule(sv.Applet)))
		return j.batch(se.ISDAID, answers[0], names, cmds...)
	case 7:
		if err := j.check(answers); err != nil {
			return Reply{}, err
		}
		return Reply{Done: true}, nil
	}
	return Reply{}, errors.New("the job is over")
}

// drawKeys is a new key set for the supplementary security domain:
// random TEST KEYS, kept by this server and the element only.
func (s *Server) drawKeys() (se.Keys, error) {
	k := se.Keys{Version: 0x30}
	for _, p := range []*[]byte{&k.ENC, &k.MAC, &k.DEK} {
		b, err := s.random(16)
		if err != nil {
			return se.Keys{}, err
		}
		*p = b
	}
	return k, nil
}

// Card is how the relaying app reaches the element: a channel to each
// applet (opened on first use, se.channel), its commands through it
// (se.transmit).
type Card interface {
	Transmit(aid, cmd []byte) ([]byte, error)
}

// Relay runs job with the TSM at url through card, as a wallet app does:
// it passes each command to the applet the server names and each answer
// back, reading neither.
func Relay(ctx context.Context, client *http.Client, url, job string, card Card) error {
	req := Request{Job: job}
	for {
		body, _ := json.Marshal(req)
		hr, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		hr.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(hr)
		if err != nil {
			return err
		}
		var rep Reply
		err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&rep)
		resp.Body.Close()
		switch {
		case resp.StatusCode != http.StatusOK:
			return fmt.Errorf("TSM: %s", resp.Status)
		case err != nil:
			return fmt.Errorf("TSM: %w", err)
		case rep.Error != "":
			return errors.New("TSM: " + rep.Error)
		case rep.Done:
			return nil
		}
		aid, err := hex.DecodeString(rep.AID)
		if err != nil {
			return errors.New("TSM: not an AID")
		}
		req = Request{Session: rep.Session, Answers: []string{}}
		for _, c := range rep.Commands {
			cmd, err := hex.DecodeString(c)
			if err != nil {
				return errors.New("TSM: not a command")
			}
			r, err := card.Transmit(aid, cmd)
			if err != nil {
				return err
			}
			req.Answers = append(req.Answers, strings.ToUpper(hex.EncodeToString(r)))
		}
	}
}
